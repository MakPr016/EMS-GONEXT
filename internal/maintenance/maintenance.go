// Package maintenance reads the maintenance flag (`system{_id:"maintenance"}`, written only by the
// migrator user via cmd/ops or cmd/restore) and verifies operator bypass tokens.
package maintenance

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"

	"gonext/internal/db"
	"gonext/internal/secure"
)

// State is the maintenance flag document.
type State struct {
	Enabled bool      `bson:"enabled" json:"enabled"`
	Message string    `bson:"message" json:"message,omitempty"`
	Since   time.Time `bson:"since" json:"since,omitempty"`
	By      string    `bson:"by" json:"by,omitempty"`
}

// CacheTTL bounds how stale the in-process view of the flag may be.
const CacheTTL = 5 * time.Second

var (
	mu       sync.Mutex
	cached   State
	cachedAt time.Time
)

// Current returns the (cached) maintenance state. If the flag cannot be read and there is no
// cached value, maintenance is reported as off: an unreachable database surfaces through the
// ordinary error paths rather than through a misleading maintenance page.
func Current(ctx context.Context) State {
	mu.Lock()
	defer mu.Unlock()
	if time.Since(cachedAt) < CacheTTL {
		return cached
	}
	d, err := db.DB()
	if err != nil {
		return cached
	}
	s, err := Read(ctx, d)
	if err != nil {
		return cached
	}
	cached, cachedAt = s, time.Now()
	return cached
}

// Read loads the flag directly (no cache).
func Read(ctx context.Context, d *mongo.Database) (State, error) {
	var s State
	err := d.Collection(db.CollSystem).FindOne(ctx, bson.M{"_id": db.SystemMaintenanceID}).Decode(&s)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return State{}, nil
	}
	return s, err
}

// Write sets the flag. Only ops tooling running as the migrator user can do this; the app role
// has read-only access to `system`.
func Write(ctx context.Context, d *mongo.Database, s State) error {
	_, err := d.Collection(db.CollSystem).UpdateOne(ctx,
		bson.M{"_id": db.SystemMaintenanceID},
		bson.M{"$set": bson.M{"enabled": s.Enabled, "message": s.Message, "since": s.Since, "by": s.By}},
		optsUpsert())
	return err
}

// ResetCache drops the in-process cache (tests).
func ResetCache() {
	mu.Lock()
	cachedAt = time.Time{}
	mu.Unlock()
}

// --- bypass tokens -------------------------------------------------------------------------------

const bypassPrefix = "mb1."

// MintBypass creates a token valid until now+ttl: "mb1.<b64(expiryUnix|id)>.<b64(hmac)>".
func MintBypass(secret string, ttl time.Duration, now time.Time) (token, id string, expires time.Time) {
	expires = now.Add(ttl).UTC().Truncate(time.Second)
	idBytes := secure.RandomBytes(12)
	payload := make([]byte, 8, 8+len(idBytes))
	binary.BigEndian.PutUint64(payload, uint64(expires.Unix()))
	payload = append(payload, idBytes...)
	mac := secure.HMACSHA256([]byte(secret), append([]byte(bypassPrefix), payload...))
	enc := base64.RawURLEncoding
	return bypassPrefix + enc.EncodeToString(payload) + "." + enc.EncodeToString(mac),
		enc.EncodeToString(idBytes), expires
}

// BypassExpiry extracts the expiry from a token without verifying it (call VerifyBypass first).
func BypassExpiry(token string) (time.Time, bool) {
	parts := strings.Split(strings.TrimPrefix(token, bypassPrefix), ".")
	if len(parts) != 2 {
		return time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(payload) != 20 {
		return time.Time{}, false
	}
	return time.Unix(int64(binary.BigEndian.Uint64(payload[:8])), 0), true
}

// VerifyBypass checks a token's signature (constant time) and expiry.
func VerifyBypass(secret, token string, now time.Time) bool {
	if secret == "" || !strings.HasPrefix(token, bypassPrefix) {
		return false
	}
	parts := strings.Split(strings.TrimPrefix(token, bypassPrefix), ".")
	if len(parts) != 2 {
		return false
	}
	enc := base64.RawURLEncoding
	payload, err1 := enc.DecodeString(parts[0])
	mac, err2 := enc.DecodeString(parts[1])
	if err1 != nil || err2 != nil || len(payload) != 20 {
		return false
	}
	want := secure.HMACSHA256([]byte(secret), append([]byte(bypassPrefix), payload...))
	if !secure.Equal(string(mac), string(want)) {
		return false
	}
	exp := time.Unix(int64(binary.BigEndian.Uint64(payload[:8])), 0)
	return now.Before(exp)
}
