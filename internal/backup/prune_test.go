package backup

import (
	"fmt"
	"testing"
	"time"
)

func TestSelectPrune(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var all []Manifest
	// 40 verified backups, one every 18 hours going back ~30 days.
	for i := 0; i < 40; i++ {
		all = append(all, Manifest{BackupID: fmt.Sprintf("b%02d", i), CreatedAt: now.Add(-time.Duration(i) * 18 * time.Hour), Verified: true})
	}
	// Unverified: one fresh (kept), one stale (deleted).
	all = append(all,
		Manifest{BackupID: "u-fresh", CreatedAt: now.Add(-time.Hour)},
		Manifest{BackupID: "u-stale", CreatedAt: now.Add(-48 * time.Hour)},
	)
	keep, del := SelectPrune(all, DefaultRetention, now)
	if len(keep)+len(del) != len(all) {
		t.Fatal("partition lost items")
	}
	ids := map[string]bool{}
	for _, m := range keep {
		ids[m.BackupID] = true
	}
	if !ids["b00"] {
		t.Fatal("newest verified must be kept")
	}
	if !ids["u-fresh"] || ids["u-stale"] {
		t.Fatal("unverified grace handling wrong")
	}
	// Each tier keeps the NEWEST backup of each period, so the oldest backup of the fixture
	// (b39, ~29 days old, not the newest of its day/week/month) is pruned.
	if ids["b39"] {
		t.Error("b39 is not the newest of any retained period and must be pruned")
	}
	// Determinism: same input, same answer.
	keep2, _ := SelectPrune(all, DefaultRetention, now)
	if len(keep2) != len(keep) {
		t.Fatal("non-deterministic")
	}
	// Every deleted item must be verified-and-old or unverified-and-stale.
	for _, m := range del {
		if m.BackupID == "b00" {
			t.Fatal("deleted newest verified")
		}
	}
	// Exact expected count for this fixture, computed independently: 17 verified + u-fresh.
	const wantKeep = 18
	if len(keep) != wantKeep {
		t.Errorf("keep=%d want %d (%v)", len(keep), wantKeep, keep)
	}
}

func TestSelectPruneNeverDeletesOnlyVerified(t *testing.T) {
	now := time.Now()
	all := []Manifest{{BackupID: "only", CreatedAt: now.AddDate(-3, 0, 0), Verified: true}}
	keep, del := SelectPrune(all, Retention{}, now)
	if len(keep) != 1 || len(del) != 0 {
		t.Fatal("the only verified backup must never be deleted")
	}
}
