package invoices

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/db"
	"gonext/internal/outbox"
)

type series struct {
	coll    string
	noField string
	prefix  string // also the counter key prefix: counters{_id: "<prefix-lower>:<FY>"}
	counter string
	email   bool
}

var (
	invoiceSeries = series{coll: db.CollInvoices, noField: "invoiceNo", prefix: "INV", counter: "invoice", email: true}
	receiptSeries = series{coll: db.CollReceipts, noField: "receiptNo", prefix: "RCPT", counter: "receipt"}
)

// FormatNo builds a document number, e.g. INV/2026-27/000123.
func FormatNo(prefix, fy string, seq int64) string { return fmt.Sprintf("%s/%s/%06d", prefix, fy, seq) }

const numberBatch = 100

var errChanged = errors.New("a document changed while being numbered")

type pendingDoc struct {
	ID       bson.ObjectID `bson:"_id"`
	PaidAt   time.Time     `bson:"paidAt"`
	FY       *string       `bson:"fy"`
	OrderNo  string        `bson:"orderNo"`
	Snapshot struct {
		Buyer Party     `bson:"buyer"`
		Event EventSnap `bson:"event"`
	} `bson:"snapshot"`
}

func (p *pendingDoc) fy() string {
	if p.FY != nil && *p.FY != "" {
		return *p.FY // reissued invoices carry the FY of their reissue date
	}
	return FY(p.PaidAt)
}

// AssignNumbers numbers settled invoices, then receipts, until none are ready or ctx ends.
// The caller holds the job lease. It returns how many were numbered and how many ready ones
// remain.
func AssignNumbers(ctx context.Context, c *mongo.Client, d *mongo.Database, now time.Time) (int64, int64, error) {
	var done, remaining int64
	for _, s := range []series{invoiceSeries, receiptSeries} {
		n, err := s.run(ctx, c, d, now)
		done += n
		if err != nil {
			return done, 0, err
		}
		left, err := d.Collection(s.coll).CountDocuments(ctx, s.readyFilter(now))
		if err != nil {
			return done, 0, err
		}
		remaining += left
	}
	return done, remaining, nil
}

func (s series) readyFilter(now time.Time) bson.M {
	return bson.M{"status": StatusPending, "paidAt": bson.M{"$lte": now.Add(-SettleWindow)}}
}

func (s series) run(ctx context.Context, c *mongo.Client, d *mongo.Database, now time.Time) (int64, error) {
	var done int64
	for ctx.Err() == nil {
		cur, err := d.Collection(s.coll).Find(ctx, s.readyFilter(now),
			options.Find().SetSort(bson.D{{Key: "paidAt", Value: 1}, {Key: "_id", Value: 1}}).SetLimit(numberBatch))
		if err != nil {
			return done, err
		}
		var docs []pendingDoc
		if err := cur.All(ctx, &docs); err != nil {
			return done, err
		}
		if len(docs) == 0 {
			return done, nil
		}
		// Consecutive runs of the same FY, each numbered in one transaction.
		for start := 0; start < len(docs); {
			end := start + 1
			for end < len(docs) && docs[end].fy() == docs[start].fy() {
				end++
			}
			if err := s.numberRun(ctx, c, d, docs[start:end], now); err != nil {
				return done, err
			}
			done += int64(end - start)
			start = end
		}
	}
	return done, nil
}

func (s series) numberRun(ctx context.Context, c *mongo.Client, d *mongo.Database, docs []pendingDoc, now time.Time) error {
	fy := docs[0].fy()
	return db.WithTx(ctx, c, func(tx context.Context) error {
		var ctr struct {
			Seq int64 `bson:"seq"`
		}
		n := int64(len(docs))
		err := d.Collection(db.CollCounters).FindOneAndUpdate(tx, bson.M{"_id": s.counter + ":" + fy},
			bson.M{"$inc": bson.M{"seq": n}},
			options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Decode(&ctr)
		if err != nil {
			return err
		}
		first := ctr.Seq - n + 1
		for i, doc := range docs {
			no := FormatNo(s.prefix, fy, first+int64(i))
			r, err := d.Collection(s.coll).UpdateOne(tx, bson.M{"_id": doc.ID, "status": StatusPending},
				bson.M{"$set": bson.M{s.noField: no, "status": StatusIssued, "fy": fy, "issuedAt": now}})
			if err != nil {
				return err
			}
			if r.ModifiedCount != 1 {
				return errChanged // abort: no number is consumed
			}
			if s.email && doc.Snapshot.Buyer.Email != "" {
				if _, err := outbox.Enqueue(tx, d, outbox.Msg{
					Kind: "invoice_ready", To: doc.Snapshot.Buyer.Email, DedupeKey: "invoice_ready:" + doc.ID.Hex(),
					Payload: bson.M{"Name": doc.Snapshot.Buyer.Name, "Title": doc.Snapshot.Event.Title, "InvoiceNo": no,
						"OrderNo": doc.OrderNo, "path": "/orders/" + doc.OrderNo},
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}
