// Package jobs is the resumable batch-job queue (plan A2.2). Business transactions enqueue one
// row; the cron `jobs` step processes it in bounded batches, each batch in its own transaction
// that also advances the job's cursor, so a crash at any point resumes without repeating or
// skipping work.
package jobs

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"gonext/internal/alert"
	"gonext/internal/db"
	"gonext/internal/logx"
)

// Status values.
const (
	StatusQueued  = "queued"
	StatusRunning = "running"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// MaxAttempts before a job is marked failed (and an alert raised).
const MaxAttempts = 8

// Lease is how long a claimed job is hidden from other runners.
const Lease = 2 * time.Minute

// Progress is shown in the admin UI ("Notifying attendees… 3,200 / 10,000").
type Progress struct {
	Done  int64 `bson:"done" json:"done"`
	Total int64 `bson:"total" json:"total"`
}

// Job is a jobs document.
type Job struct {
	ID         bson.ObjectID `bson:"_id" json:"id"`
	Kind       string        `bson:"kind" json:"kind"`
	Status     string        `bson:"status" json:"status"`
	Payload    bson.M        `bson:"payload" json:"-"`
	Cursor     any           `bson:"cursor,omitempty" json:"-"`
	Progress   *Progress     `bson:"progress,omitempty" json:"progress,omitempty"`
	Attempts   int           `bson:"attempts" json:"attempts"`
	Prepared   bool          `bson:"prepared,omitempty" json:"-"`
	LastError  *string       `bson:"lastError,omitempty" json:"lastError,omitempty"`
	LeaseUntil *time.Time    `bson:"leaseUntil,omitempty" json:"-"`
	CreatedAt  time.Time     `bson:"createdAt" json:"createdAt"`
	UpdatedAt  time.Time     `bson:"updatedAt" json:"updatedAt"`
	FinishedAt *time.Time    `bson:"finishedAt,omitempty" json:"finishedAt,omitempty"`
}

// BatchResult is what one batch reports back.
type BatchResult struct {
	Cursor    any   // new cursor (saved with the batch)
	Processed int64 // items handled in this batch
	Done      bool  // no more work
}

// Handler implements a job kind.
type Handler struct {
	// Total counts the work up front for progress display (optional).
	Total func(ctx context.Context, d *mongo.Database, j *Job) (int64, error)
	// Prepare runs once before the first batch, outside any transaction, for work that needs
	// external calls (e.g. terminating payment-gateway orders). It must be safe to repeat; the
	// job is marked prepared only after it succeeds.
	Prepare func(ctx context.Context, d *mongo.Database, j *Job) error
	// Batch processes the next batch after j.Cursor. It runs inside a transaction (tx); it must
	// only touch the database through tx and must not do external I/O.
	Batch func(tx context.Context, d *mongo.Database, j *Job) (BatchResult, error)
}

var (
	mu       sync.RWMutex
	handlers = map[string]Handler{}
)

// Register adds a handler for kind (from package init).
func Register(kind string, h Handler) {
	mu.Lock()
	defer mu.Unlock()
	handlers[kind] = h
}

func handler(kind string) (Handler, bool) {
	mu.RLock()
	defer mu.RUnlock()
	h, ok := handlers[kind]
	return h, ok
}

// Enqueue inserts a queued job. Pass the business transaction's context so the job exists if
// and only if the change commits.
func Enqueue(ctx context.Context, d *mongo.Database, kind string, payload bson.M, now time.Time) (bson.ObjectID, error) {
	res, err := d.Collection(db.CollJobs).InsertOne(ctx, bson.M{
		"kind": kind, "status": StatusQueued, "payload": payload, "attempts": 0,
		"progress": bson.M{"done": int64(0), "total": int64(0)}, "createdAt": now, "updatedAt": now,
	})
	if err != nil {
		return bson.ObjectID{}, err
	}
	id, _ := res.InsertedID.(bson.ObjectID)
	return id, nil
}

// claim takes the oldest runnable job under a lease.
func claim(ctx context.Context, d *mongo.Database, now time.Time) (*Job, error) {
	var j Job
	err := d.Collection(db.CollJobs).FindOneAndUpdate(ctx,
		bson.M{
			"status": bson.M{"$in": bson.A{StatusQueued, StatusRunning}},
			"$or":    bson.A{bson.M{"leaseUntil": nil}, bson.M{"leaseUntil": bson.M{"$lt": now}}},
		},
		bson.M{"$set": bson.M{"status": StatusRunning, "leaseUntil": now.Add(Lease), "updatedAt": now}},
		options.FindOneAndUpdate().SetSort(bson.D{{Key: "createdAt", Value: 1}}).SetReturnDocument(options.After),
	).Decode(&j)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return nil, nil
	}
	return &j, err
}

// Summary reports a run.
type Summary struct {
	Processed int64
	Remaining int64
	Errors    int64
	LastError string
}

// Run processes runnable jobs batch by batch until ctx is done or nothing is left.
func Run(ctx context.Context, c *mongo.Client, d *mongo.Database, now func() time.Time) Summary {
	var s Summary
	for ctx.Err() == nil {
		j, err := claim(ctx, d, now())
		if err != nil {
			s.Errors++
			s.LastError = err.Error()
			break
		}
		if j == nil {
			break
		}
		n, err := runJob(ctx, c, d, j, now)
		s.Processed += n
		if err != nil {
			s.Errors++
			s.LastError = err.Error()
		}
	}
	s.Remaining, _ = d.Collection(db.CollJobs).CountDocuments(context.WithoutCancel(ctx),
		bson.M{"status": bson.M{"$in": bson.A{StatusQueued, StatusRunning}}})
	return s
}

func runJob(ctx context.Context, c *mongo.Client, d *mongo.Database, j *Job, now func() time.Time) (int64, error) {
	coll := d.Collection(db.CollJobs)
	h, ok := handler(j.Kind)
	if !ok {
		return 0, fail(ctx, d, j, fmt.Errorf("no handler for job kind %q", j.Kind), now(), true)
	}
	if h.Prepare != nil && !j.Prepared {
		if err := h.Prepare(ctx, d, j); err != nil {
			if ctx.Err() != nil {
				return 0, nil
			}
			return 0, fail(ctx, d, j, fmt.Errorf("prepare: %w", err), now(), false)
		}
		if _, err := coll.UpdateByID(ctx, j.ID, bson.M{"$set": bson.M{"prepared": true}}); err != nil {
			return 0, err
		}
		j.Prepared = true
	}
	if h.Total != nil && (j.Progress == nil || (j.Progress.Total == 0 && j.Progress.Done == 0)) {
		if total, err := h.Total(ctx, d, j); err == nil {
			_, _ = coll.UpdateByID(ctx, j.ID, bson.M{"$set": bson.M{"progress.total": total}})
			j.Progress = &Progress{Total: total}
		}
	}
	var processed int64
	for ctx.Err() == nil {
		var res BatchResult
		err := db.WithTx(ctx, c, func(tx context.Context) error {
			// Re-read inside the transaction: the batch must start from the committed cursor.
			var cur Job
			if err := coll.FindOne(tx, bson.M{"_id": j.ID, "status": StatusRunning}).Decode(&cur); err != nil {
				return err
			}
			r, err := h.Batch(tx, d, &cur)
			if err != nil {
				return err
			}
			t := now()
			set := bson.M{"cursor": r.Cursor, "updatedAt": t, "leaseUntil": t.Add(Lease)}
			if r.Done {
				set["status"] = StatusDone
				set["finishedAt"] = t
				set["leaseUntil"] = nil
			}
			if _, err := coll.UpdateByID(tx, j.ID, bson.M{"$set": set, "$inc": bson.M{"progress.done": r.Processed}}); err != nil {
				return err
			}
			res = r
			return nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return processed, nil // budget ran out mid-batch: the lease expires and the next run resumes
			}
			return processed, fail(ctx, d, j, err, now(), false)
		}
		processed += res.Processed
		if res.Done {
			logx.L(ctx).Info("job done", "jobId", j.ID.Hex(), "kind", j.Kind)
			return processed, nil
		}
	}
	return processed, nil
}

// fail records an error. The job is retried on a later run (lease cleared) until MaxAttempts.
func fail(ctx context.Context, d *mongo.Database, j *Job, cause error, now time.Time, permanent bool) error {
	msg := cause.Error()
	if len(msg) > 500 {
		msg = msg[:500]
	}
	attempts := j.Attempts + 1
	set := bson.M{"attempts": attempts, "lastError": msg, "updatedAt": now, "leaseUntil": now.Add(time.Minute)}
	if permanent || attempts >= MaxAttempts {
		set["status"] = StatusFailed
		set["finishedAt"] = now
		set["leaseUntil"] = nil
		alert.Raise(ctx, "job_failed", "background job failed permanently", "jobId", j.ID.Hex(), "kind", j.Kind, "err", msg)
	}
	_, _ = d.Collection(db.CollJobs).UpdateByID(context.WithoutCancel(ctx), j.ID, bson.M{"$set": set})
	return cause
}

// ForEvent lists the most recent jobs of an event (management UI).
func ForEvent(ctx context.Context, d *mongo.Database, eventID bson.ObjectID, limit int64) ([]Job, error) {
	cur, err := d.Collection(db.CollJobs).Find(ctx, bson.M{"payload.eventId": eventID},
		options.Find().SetSort(bson.D{{Key: "createdAt", Value: -1}}).SetLimit(limit))
	if err != nil {
		return nil, err
	}
	out := []Job{}
	return out, cur.All(ctx, &out)
}
