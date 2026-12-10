package migrate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"

	"gonext/internal/schema"
)

func TestRegistryValidAndRequiredVersion(t *testing.T) {
	all, err := All()
	if err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no migrations registered")
	}
	if schema.RequiredSchemaVersion > Latest() {
		t.Fatalf("RequiredSchemaVersion %d exceeds latest migration %d", schema.RequiredSchemaVersion, Latest())
	}
	for _, mg := range all {
		if _, err := Checksum(mg); err != nil {
			t.Fatalf("checksum %d: %v", mg.Version, err)
		}
	}
}

func TestTightenings(t *testing.T) {
	old := bson.M{"$jsonSchema": bson.M{
		"required": bson.A{"a"},
		"properties": bson.M{
			"status": bson.M{"enum": bson.A{"x", "y"}},
			"n":      bson.M{"bsonType": bson.A{"int", "long"}},
		},
	}}
	loosened := bson.M{"$jsonSchema": bson.M{
		"required": bson.A{"a"},
		"properties": bson.M{
			"status": bson.M{"enum": bson.A{"x", "y", "z"}},
			"n":      bson.M{"bsonType": bson.A{"int", "long", "double"}},
			"new":    bson.M{"bsonType": "string"},
		},
	}}
	if got := Tightenings(old, loosened); len(got) != 0 {
		t.Fatalf("widening must not warn, got %v", got)
	}
	tight := bson.M{"$jsonSchema": bson.M{
		"required": bson.A{"a", "b"},
		"properties": bson.M{
			"status": bson.M{"enum": bson.A{"x"}},
			"n":      bson.M{"bsonType": "int"},
		},
	}}
	got := strings.Join(Tightenings(old, tight), ";")
	for _, want := range []string{"required +b", "status.enum -y", "n.bsonType -long"} {
		if !strings.Contains(got, want) {
			t.Errorf("tightenings %q missing %q", got, want)
		}
	}
}

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.2.3", "1.2.3", 0}, {"1.2.10", "1.2.9", 1}, {"v2.0.0", "1.9.9", 1},
		{"0.0.0-dev", "0.1.0", -1}, {"1.0", "1.0.0", 0},
	}
	for _, c := range cases {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%s,%s)=%d want %d", c.a, c.b, got, c.want)
		}
	}
}

func TestBackupGate(t *testing.T) {
	now := time.Now()
	lookup := func(id string) (BackupInfo, error) {
		switch id {
		case "fresh":
			return BackupInfo{CreatedAt: now.Add(-10 * time.Minute), Verified: true}, nil
		case "old":
			return BackupInfo{CreatedAt: now.Add(-2 * time.Hour), Verified: true}, nil
		case "unverified":
			return BackupInfo{CreatedAt: now, Verified: false}, nil
		}
		return BackupInfo{}, errors.New("not found")
	}
	if _, err := CheckBackupGate(BackupGateInput{Production: true}, lookup, now); !errors.Is(err, ErrNoBackupGate) {
		t.Fatalf("production without gate must be refused, got %v", err)
	}
	if ref, err := CheckBackupGate(BackupGateInput{}, lookup, now); err != nil || ref != "" {
		t.Fatalf("development needs no gate: %q %v", ref, err)
	}
	if ref, err := CheckBackupGate(BackupGateInput{Production: true, BackupID: "fresh"}, lookup, now); err != nil || ref != "fresh" {
		t.Fatalf("fresh backup must pass: %q %v", ref, err)
	}
	for _, id := range []string{"old", "unverified", "missing"} {
		if _, err := CheckBackupGate(BackupGateInput{Production: true, BackupID: id}, lookup, now); err == nil {
			t.Errorf("backup %s must be refused", id)
		}
	}
	if ref, _ := CheckBackupGate(BackupGateInput{Production: true, AtlasSnapshotAck: "snap1"}, lookup, now); ref != "atlas:snap1" {
		t.Fatalf("atlas ack ref = %q", ref)
	}
}
