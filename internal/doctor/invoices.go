package doctor

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Phase 5 invariants: invoice and receipt numbers run 1..N per financial year with no gaps or
// duplicates, and each FY counter equals its N (a counter ahead of the documents means a
// number was consumed without a document).
func init() {
	Register(Check{Name: "invoice_numbers_contiguous", Run: numbering("invoices", "invoiceNo", "INV", "invoice")})
	Register(Check{Name: "receipt_numbers_contiguous", Run: numbering("receipts", "receiptNo", "RCPT", "receipt")})
}

func numbering(coll, field, prefix, counter string) func(context.Context, *mongo.Database, Options) error {
	return func(ctx context.Context, d *mongo.Database, _ Options) error {
		cur, err := d.Collection(coll).Find(ctx, bson.M{field: bson.M{"$type": "string"}},
			options.Find().SetProjection(bson.M{field: 1}))
		if err != nil {
			return err
		}
		seqs := map[string][]int{}
		var bad []string
		for cur.Next(ctx) {
			var m bson.M
			if err := cur.Decode(&m); err != nil {
				return err
			}
			no, _ := m[field].(string)
			parts := strings.Split(no, "/")
			n, err := strconv.Atoi(func() string {
				if len(parts) == 3 {
					return parts[2]
				}
				return ""
			}())
			if len(parts) != 3 || parts[0] != prefix || err != nil {
				bad = append(bad, "malformed "+no)
				continue
			}
			seqs[parts[1]] = append(seqs[parts[1]], n)
		}
		if err := cur.Err(); err != nil {
			return err
		}
		for fy, ns := range seqs {
			sort.Ints(ns)
			for i, n := range ns {
				if n != i+1 {
					bad = append(bad, fmt.Sprintf("%s FY %s: expected %d, found %d (gap or duplicate)", prefix, fy, i+1, n))
					break
				}
			}
			var c struct {
				Seq int64 `bson:"seq"`
			}
			if err := d.Collection("counters").FindOne(ctx, bson.M{"_id": counter + ":" + fy}).Decode(&c); err != nil || c.Seq != int64(len(ns)) {
				bad = append(bad, fmt.Sprintf("%s FY %s: counter %d, documents %d", prefix, fy, c.Seq, len(ns)))
			}
		}
		return findings(coll+" numbering problems", bad)
	}
}
