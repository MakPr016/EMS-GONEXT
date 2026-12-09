// Package outbox implements the transactional email outbox.
//
// Business code calls Enqueue inside the same transaction as the business change, so an email
// is queued if and only if the change commits. Delivery happens either immediately after the
// commit (SendNow, for auth emails) or from the cron drain. Every send first claims the row with
// a short lease (nextAttemptAt pushed forward), so SendNow and the drain never deliver the same
// row twice.
package outbox

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/alert"
	"gonext/internal/config"
	"gonext/internal/db"
	"gonext/internal/mail"
	"gonext/internal/secure"
)

// Status values.
const (
	StatusPending        = "pending"
	StatusSent           = "sent"
	StatusFailed         = "failed"
	StatusSkippedRestore = "skipped_restore"
)

// MaxAttempts before a row is marked failed and an alert fires.
const MaxAttempts = 5

// Backoff after the n-th failed attempt (1-based).
var Backoff = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour}

// claimLease is how long a claimed row is hidden from other senders.
const claimLease = 2 * time.Minute

// Msg is a queued email.
type Msg struct {
	Kind      string
	To        string
	Payload   bson.M
	DedupeKey string // optional; unique when set (idempotent fan-out)
}

// Row is a stored outbox document.
type Row struct {
	ID            bson.ObjectID `bson:"_id"`
	Kind          string        `bson:"kind"`
	To            string        `bson:"to"`
	Payload       bson.M        `bson:"payload"`
	Status        string        `bson:"status"`
	Attempts      int           `bson:"attempts"`
	NextAttemptAt time.Time     `bson:"nextAttemptAt"`
	CreatedAt     time.Time     `bson:"createdAt"`
}

// Enqueue inserts a pending row. Pass the transaction's context to make it atomic with the
// business change. A duplicate DedupeKey is not an error (the row already exists).
//
// Inside a transaction a duplicate-key error would abort the whole transaction, so an existing
// DedupeKey is looked up first; two transactions racing on the same key conflict on the insert
// and the retried one then finds the row.
func Enqueue(ctx context.Context, d *mongo.Database, m Msg) (bson.ObjectID, error) {
	if m.DedupeKey != "" {
		n, err := d.Collection(db.CollOutbox).CountDocuments(ctx, bson.M{"dedupeKey": m.DedupeKey}, options.Count().SetLimit(1))
		if err != nil {
			return bson.ObjectID{}, err
		}
		if n > 0 {
			return bson.ObjectID{}, nil
		}
	}
	now := time.Now().UTC()
	doc := bson.M{
		"kind": m.Kind, "to": m.To, "payload": m.Payload, "status": StatusPending,
		"attempts": 0, "nextAttemptAt": now, "createdAt": now,
	}
	if m.Payload == nil {
		doc["payload"] = bson.M{}
	}
	if m.DedupeKey != "" {
		doc["dedupeKey"] = m.DedupeKey
	}
	res, err := d.Collection(db.CollOutbox).InsertOne(ctx, doc)
	if err != nil {
		if m.DedupeKey != "" && db.IsDuplicateKey(err) {
			return bson.ObjectID{}, nil
		}
		return bson.ObjectID{}, err
	}
	id, _ := res.InsertedID.(bson.ObjectID)
	return id, nil
}

// SealToken encrypts a one-time token for storage in an outbox payload (AAD = kind), so a
// database read does not yield usable links.
func SealToken(s *secure.Sealer, kind, token string) string {
	return s.Seal([]byte(token), []byte(kind))
}

// Sender delivers outbox rows.
type Sender struct {
	D            *mongo.Database
	Provider     mail.Provider
	From         string
	AppURL       string
	Sealer       *secure.Sealer
	MaxPerMinute int
}

// DefaultSender builds a Sender from configuration and the shared database.
func DefaultSender() (*Sender, error) {
	core, err := config.LoadCore()
	if err != nil {
		return nil, err
	}
	a, err := config.LoadAuth()
	if err != nil {
		return nil, err
	}
	d, err := db.DB()
	if err != nil {
		return nil, err
	}
	s, err := secure.NewSealer(a.DataEncKey)
	if err != nil {
		return nil, err
	}
	return &Sender{D: d, Provider: mail.FromConfig(a), From: a.MailFrom,
		AppURL: core.AppURL.String(), Sealer: s, MaxPerMinute: a.MailMaxPerMinute}, nil
}

// claim takes a due pending row (optionally a specific one) under a short lease.
func (s *Sender) claim(ctx context.Context, filter bson.M, now time.Time) (*Row, error) {
	f := bson.M{"status": StatusPending, "nextAttemptAt": bson.M{"$lte": now}}
	for k, v := range filter {
		f[k] = v
	}
	var r Row
	err := s.D.Collection(db.CollOutbox).FindOneAndUpdate(ctx, f,
		bson.M{"$set": bson.M{"nextAttemptAt": now.Add(claimLease)}},
		options.FindOneAndUpdate().SetSort(bson.D{{Key: "nextAttemptAt", Value: 1}}).SetReturnDocument(options.After),
	).Decode(&r)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return &r, err
}

func (s *Sender) render(r *Row) (mail.Message, error) {
	data := map[string]any{}
	for k, v := range r.Payload {
		data[k] = v
	}
	if enc, ok := r.Payload["tokenEnc"].(string); ok {
		tok, err := s.Sealer.Open(enc, []byte(r.Kind))
		if err != nil {
			return mail.Message{}, fmt.Errorf("decrypt token: %w", err)
		}
		path, _ := r.Payload["path"].(string)
		data["Link"] = s.AppURL + path + "?token=" + url.QueryEscape(string(tok))
		delete(data, "tokenEnc")
	} else if path, ok := r.Payload["path"].(string); ok && strings.HasPrefix(path, "/") {
		data["Link"] = s.AppURL + path
	}
	return mail.Render(r.Kind, r.To, data)
}

// deliver sends a claimed row and records the outcome.
func (s *Sender) deliver(ctx context.Context, r *Row, now time.Time) error {
	coll := s.D.Collection(db.CollOutbox)
	msg, err := s.render(r)
	if err == nil {
		sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		err = s.Provider.Send(sctx, s.From, msg)
		cancel()
	}
	if err == nil {
		_, uerr := coll.UpdateByID(context.WithoutCancel(ctx), r.ID, bson.M{"$set": bson.M{"status": StatusSent, "sentAt": now, "lastError": nil}})
		return uerr
	}
	attempts := r.Attempts + 1
	set := bson.M{"attempts": attempts, "lastError": truncate(err.Error(), 500)}
	if attempts >= MaxAttempts {
		set["status"] = StatusFailed
		alert.Raise(ctx, "outbox_failed", "email permanently failed", "outboxId", r.ID.Hex(), "kind", r.Kind)
	} else {
		set["nextAttemptAt"] = now.Add(Backoff[attempts-1])
	}
	_, _ = coll.UpdateByID(context.WithoutCancel(ctx), r.ID, bson.M{"$set": set})
	return err
}

// SendNow makes one best-effort delivery attempt of a just-committed row (3 s budget). On failure
// the row stays pending for the cron drain; the caller's response is the same either way.
func (s *Sender) SendNow(ctx context.Context, id bson.ObjectID) error {
	if id.IsZero() {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	now := time.Now().UTC()
	r, err := s.claim(ctx, bson.M{"_id": id}, now)
	if err != nil || r == nil {
		return err
	}
	return s.deliver(ctx, r, now)
}

// DrainResult summarises a drain.
type DrainResult struct {
	Sent, Failed, Remaining int64
}

// Drain delivers due rows until ctx is done or the per-minute send budget is used.
func (s *Sender) Drain(ctx context.Context) (DrainResult, error) {
	var res DrainResult
	coll := s.D.Collection(db.CollOutbox)
	now := time.Now().UTC()
	sentLastMinute, err := coll.CountDocuments(ctx, bson.M{"status": StatusSent, "sentAt": bson.M{"$gte": now.Add(-time.Minute)}})
	if err != nil {
		return res, err
	}
	budget := int64(s.MaxPerMinute) - sentLastMinute
	for budget > 0 && ctx.Err() == nil {
		now = time.Now().UTC()
		r, err := s.claim(ctx, nil, now)
		if err != nil {
			return res, err
		}
		if r == nil {
			break
		}
		if err := s.deliver(ctx, r, now); err != nil {
			res.Failed++
		} else {
			res.Sent++
			budget--
		}
	}
	res.Remaining, _ = coll.CountDocuments(context.WithoutCancel(ctx), bson.M{"status": StatusPending, "nextAttemptAt": bson.M{"$lte": time.Now().UTC()}})
	return res, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
