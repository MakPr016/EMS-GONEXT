package auth

import (
	"context"
	"errors"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/secure"
)

// Session errors.
var (
	ErrSessionInvalid = errors.New("session invalid or expired")
	ErrRefreshReuse   = errors.New("refresh token reuse detected; session family revoked")
	errRotateConflict = errors.New("refresh rotation lost the race")
)

// HashToken is the storage hash of an opaque token.
func HashToken(tok string) string { return secure.SHA256Hex(tok) }

// Meta is request metadata recorded on sessions.
type Meta struct {
	UserAgent string
	IP        string
}

func (m Meta) ua() string {
	if len(m.UserAgent) > 512 {
		return m.UserAgent[:512]
	}
	return m.UserAgent
}

// newSession inserts a refresh session and returns (sessionID, plaintext refresh token).
func newSession(ctx context.Context, d *mongo.Database, uid bson.ObjectID, family bson.ObjectID, meta Meta, now time.Time) (bson.ObjectID, string, error) {
	tok := secure.RandomToken(32)
	id := bson.NewObjectID()
	_, err := d.Collection(db.CollSessions).InsertOne(ctx, bson.M{
		"_id": id, "userId": uid, "kind": KindRefresh, "familyId": family, "tokenHash": HashToken(tok),
		"expiresAt": now.Add(RefreshTTL), "createdAt": now, "lastUsedAt": now, "attempts": 0,
		"userAgent": meta.ua(), "ip": meta.IP,
	})
	return id, tok, err
}

// RefreshResult is the outcome of a refresh.
type RefreshResult struct {
	UserID       bson.ObjectID
	SessionID    bson.ObjectID
	RefreshToken string
}

// Rotate exchanges a refresh token for a new one (rotation with reuse detection).
//
//   - A token that was already rotated, presented again within RefreshGrace, returns the same
//     successor (decrypted from successorEnc), so concurrent tabs don't log each other out.
//   - Presented after the grace window, it revokes the whole family (theft signal).
//   - Rotation itself is a transaction: insert the successor, then conditionally mark the old
//     session replaced. The loser of a concurrent race re-reads and takes the grace path.
func Rotate(ctx context.Context, c *mongo.Client, d *mongo.Database, sealer *secure.Sealer, token string, meta Meta, now time.Time) (*RefreshResult, error) {
	coll := d.Collection(db.CollSessions)
	for attempt := 0; attempt < 3; attempt++ {
		var s Session
		err := coll.FindOne(ctx, bson.M{"tokenHash": HashToken(token), "kind": KindRefresh}).Decode(&s)
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, ErrSessionInvalid
		}
		if err != nil {
			return nil, err
		}
		if s.RevokedAt != nil || !now.Before(s.ExpiresAt) {
			return nil, ErrSessionInvalid
		}
		if s.ReplacedAt != nil {
			if s.SuccessorEnc != nil && s.SuccessorExpiresAt != nil && now.Before(*s.SuccessorExpiresAt) && s.ReplacedBy != nil {
				plain, err := sealer.Open(*s.SuccessorEnc, []byte(s.ID.Hex()))
				if err == nil {
					return &RefreshResult{UserID: s.UserID, SessionID: *s.ReplacedBy, RefreshToken: string(plain)}, nil
				}
			}
			if s.FamilyID != nil {
				_ = RevokeFamily(context.WithoutCancel(ctx), d, *s.FamilyID, now)
			}
			// Clear the expired successor lazily.
			_, _ = coll.UpdateByID(context.WithoutCancel(ctx), s.ID, bson.M{"$unset": bson.M{"successorEnc": ""}})
			return nil, ErrRefreshReuse
		}

		var res RefreshResult
		err = db.WithTx(ctx, c, func(tx context.Context) error {
			family := s.ID
			if s.FamilyID != nil {
				family = *s.FamilyID
			}
			newID, newTok, err := newSession(tx, d, s.UserID, family, meta, now)
			if err != nil {
				return err
			}
			upd, err := coll.UpdateOne(tx,
				bson.M{"_id": s.ID, "replacedAt": nil, "revokedAt": nil},
				bson.M{"$set": bson.M{
					"replacedAt": now, "replacedBy": newID, "lastUsedAt": now,
					"successorEnc":       sealer.Seal([]byte(newTok), []byte(s.ID.Hex())),
					"successorExpiresAt": now.Add(RefreshGrace),
				}})
			if err != nil {
				return err
			}
			if upd.MatchedCount == 0 {
				return errRotateConflict
			}
			res = RefreshResult{UserID: s.UserID, SessionID: newID, RefreshToken: newTok}
			return nil
		})
		if errors.Is(err, errRotateConflict) {
			continue // someone else rotated: re-read and take the grace path
		}
		if err != nil {
			return nil, err
		}
		return &res, nil
	}
	return nil, ErrSessionInvalid
}

// RevokeFamily revokes every session in a family.
func RevokeFamily(ctx context.Context, d *mongo.Database, family bson.ObjectID, now time.Time) error {
	_, err := d.Collection(db.CollSessions).UpdateMany(ctx,
		bson.M{"$or": bson.A{bson.M{"familyId": family}, bson.M{"_id": family}}, "revokedAt": nil},
		bson.M{"$set": bson.M{"revokedAt": now}, "$unset": bson.M{"successorEnc": ""}})
	return err
}

// RevokeSession revokes one session.
func RevokeSession(ctx context.Context, d *mongo.Database, sid bson.ObjectID, now time.Time) error {
	_, err := d.Collection(db.CollSessions).UpdateOne(ctx, bson.M{"_id": sid, "revokedAt": nil},
		bson.M{"$set": bson.M{"revokedAt": now}, "$unset": bson.M{"successorEnc": ""}})
	return err
}

// RevokeAllForUser revokes every session of a user except `keep` (zero = none kept).
func RevokeAllForUser(ctx context.Context, d *mongo.Database, uid, keep bson.ObjectID, now time.Time) (int64, error) {
	filter := bson.M{"userId": uid, "revokedAt": nil}
	if !keep.IsZero() {
		filter["_id"] = bson.M{"$ne": keep}
	}
	res, err := d.Collection(db.CollSessions).UpdateMany(ctx, filter,
		bson.M{"$set": bson.M{"revokedAt": now}, "$unset": bson.M{"successorEnc": ""}})
	if err != nil {
		return 0, err
	}
	return res.ModifiedCount, nil
}

// SweepSuccessors removes expired successor secrets (cron housekeeping).
func SweepSuccessors(ctx context.Context, d *mongo.Database, now time.Time) (int64, error) {
	res, err := d.Collection(db.CollSessions).UpdateMany(ctx,
		bson.M{"successorEnc": bson.M{"$exists": true}, "successorExpiresAt": bson.M{"$lt": now}},
		bson.M{"$unset": bson.M{"successorEnc": ""}})
	if err != nil {
		return 0, err
	}
	return res.ModifiedCount, nil
}
