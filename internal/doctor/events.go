package doctor

import (
	"context"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Phase 2 invariants: the event change log is complete, and every live event keeps an admin.
func init() {
	Register(Check{Name: "event_revisions_contiguous", Run: checkRevisions})
	Register(Check{Name: "event_has_admin", Lite: true, Run: checkEventAdmins})
	Register(Check{Name: "event_members_orphans", Run: checkMemberOrphans})
}

// findings joins up to 10 problems into one error.
func findings(kind string, items []string) error {
	if len(items) == 0 {
		return nil
	}
	shown := items
	if len(shown) > 10 {
		shown = shown[:10]
	}
	return fmt.Errorf("%d %s: %s", len(items), kind, strings.Join(shown, "; "))
}

// checkRevisions: for every event, revisions are exactly versions 1..events.version.
func checkRevisions(ctx context.Context, d *mongo.Database, _ Options) error {
	cur, err := d.Collection("event_revisions").Aggregate(ctx, mongo.Pipeline{
		{{Key: "$group", Value: bson.M{"_id": "$eventId", "n": bson.M{"$sum": 1}, "min": bson.M{"$min": "$version"}, "max": bson.M{"$max": "$version"}}}},
	})
	if err != nil {
		return err
	}
	revs := map[bson.ObjectID]struct{ N, Min, Max int }{}
	for cur.Next(ctx) {
		var g struct {
			ID  bson.ObjectID `bson:"_id"`
			N   int           `bson:"n"`
			Min int           `bson:"min"`
			Max int           `bson:"max"`
		}
		if err := cur.Decode(&g); err != nil {
			return err
		}
		revs[g.ID] = struct{ N, Min, Max int }{g.N, g.Min, g.Max}
	}
	if err := cur.Err(); err != nil {
		return err
	}
	ecur, err := d.Collection("events").Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"version": 1}))
	if err != nil {
		return err
	}
	var bad []string
	for ecur.Next(ctx) {
		var e struct {
			ID      bson.ObjectID `bson:"_id"`
			Version int           `bson:"version"`
		}
		if err := ecur.Decode(&e); err != nil {
			return err
		}
		r := revs[e.ID]
		if r.N != e.Version || r.Min != 1 || r.Max != e.Version {
			bad = append(bad, fmt.Sprintf("event %s version %d has %d revisions (%d..%d)", e.ID.Hex(), e.Version, r.N, r.Min, r.Max))
		}
		delete(revs, e.ID)
	}
	if err := ecur.Err(); err != nil {
		return err
	}
	for id := range revs {
		bad = append(bad, "revisions for missing event "+id.Hex())
	}
	return findings("revision log problems", bad)
}

// checkEventAdmins: every event that is not deleted has at least one admin.
func checkEventAdmins(ctx context.Context, d *mongo.Database, _ Options) error {
	cur, err := d.Collection("events").Aggregate(ctx, mongo.Pipeline{
		{{Key: "$match", Value: bson.M{"deletedAt": nil}}},
		{{Key: "$lookup", Value: bson.M{
			"from": "event_members", "localField": "_id", "foreignField": "eventId", "as": "admins",
			"pipeline": bson.A{bson.M{"$match": bson.M{"role": "admin"}}, bson.M{"$limit": 1}},
		}}},
		{{Key: "$match", Value: bson.M{"admins": bson.M{"$size": 0}}}},
		{{Key: "$project", Value: bson.M{"_id": 1}}},
	})
	if err != nil {
		return err
	}
	var bad []string
	for cur.Next(ctx) {
		var e struct {
			ID bson.ObjectID `bson:"_id"`
		}
		if err := cur.Decode(&e); err != nil {
			return err
		}
		bad = append(bad, e.ID.Hex())
	}
	if err := cur.Err(); err != nil {
		return err
	}
	return findings("events without an admin", bad)
}

// checkMemberOrphans: memberships point at existing events and users.
func checkMemberOrphans(ctx context.Context, d *mongo.Database, _ Options) error {
	var bad []string
	for _, ref := range []struct{ field, coll string }{{"eventId", "events"}, {"userId", "users"}} {
		cur, err := d.Collection("event_members").Aggregate(ctx, mongo.Pipeline{
			{{Key: "$lookup", Value: bson.M{"from": ref.coll, "localField": ref.field, "foreignField": "_id", "as": "t",
				"pipeline": bson.A{bson.M{"$project": bson.M{"_id": 1}}}}}},
			{{Key: "$match", Value: bson.M{"t": bson.M{"$size": 0}}}},
			{{Key: "$project", Value: bson.M{"_id": 1}}},
		})
		if err != nil {
			return err
		}
		for cur.Next(ctx) {
			var m struct {
				ID bson.ObjectID `bson:"_id"`
			}
			if err := cur.Decode(&m); err != nil {
				return err
			}
			bad = append(bad, fmt.Sprintf("member %s: missing %s", m.ID.Hex(), ref.field))
		}
		if err := cur.Err(); err != nil {
			return err
		}
	}
	return findings("orphaned memberships", bad)
}
