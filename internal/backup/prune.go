package backup

import (
	"fmt"
	"time"
)

// Retention is the grandfather-father-son policy (plan C1).
type Retention struct {
	SixHourly, Daily, Weekly, Monthly int
	UnverifiedGrace                   time.Duration // unverified backups younger than this are kept
}

// DefaultRetention: 4 × 6-hourly, 14 daily, 8 weekly, 12 monthly.
var DefaultRetention = Retention{SixHourly: 4, Daily: 14, Weekly: 8, Monthly: 12, UnverifiedGrace: 24 * time.Hour}

// SelectPrune partitions backups (any order) into keep and delete sets.
//   - The newest verified backup is always kept.
//   - For each tier, the newest verified backup in each of the N most recent distinct periods is
//     kept (periods: 6-hour slot, UTC day, ISO week, calendar month).
//   - Unverified backups are kept while younger than UnverifiedGrace (an upload may be
//     verifying), then deleted.
func SelectPrune(all []Manifest, r Retention, now time.Time) (keep, del []Manifest) {
	verified := []Manifest{}
	keepIDs := map[string]bool{}
	for _, m := range all {
		if m.Verified {
			verified = append(verified, m)
		} else if now.Sub(m.CreatedAt) < r.UnverifiedGrace {
			keepIDs[m.BackupID] = true
		}
	}
	sortNewestFirst(verified)
	if len(verified) > 0 {
		keepIDs[verified[0].BackupID] = true
	}
	tier := func(n int, key func(time.Time) string) {
		seen := map[string]bool{}
		for _, m := range verified {
			if len(seen) >= n {
				return
			}
			k := key(m.CreatedAt.UTC())
			if seen[k] {
				continue
			}
			seen[k] = true
			keepIDs[m.BackupID] = true
		}
	}
	tier(r.SixHourly, func(t time.Time) string { return t.Truncate(6 * time.Hour).Format(time.RFC3339) })
	tier(r.Daily, func(t time.Time) string { return t.Format("2006-01-02") })
	tier(r.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprintf("%d-W%02d", y, w) })
	tier(r.Monthly, func(t time.Time) string { return t.Format("2006-01") })

	for _, m := range all {
		if keepIDs[m.BackupID] {
			keep = append(keep, m)
		} else {
			del = append(del, m)
		}
	}
	sortNewestFirst(keep)
	sortNewestFirst(del)
	return keep, del
}

func sortNewestFirst(ms []Manifest) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && ms[j].CreatedAt.After(ms[j-1].CreatedAt); j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}
