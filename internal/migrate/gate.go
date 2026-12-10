package migrate

import (
	"errors"
	"fmt"
	"time"
)

// BackupGateInput is what `cmd/migrate up` was given (plan B7).
type BackupGateInput struct {
	Production       bool
	TakeBackup       bool   // --backup: create one now (caller does it and passes the id back in)
	BackupID         string // --backup-id <id>
	AtlasSnapshotAck string // --atlas-snapshot-ack <id>
}

// BackupInfo describes an existing backup for the --backup-id check.
type BackupInfo struct {
	CreatedAt time.Time
	Verified  bool
}

// MaxBackupAge is how old a --backup-id backup may be.
const MaxBackupAge = time.Hour

// ErrNoBackupGate is returned in production when no backup reference was supplied.
var ErrNoBackupGate = errors.New("production migrations require --backup, --backup-id <verified backup < 1h old>, or --atlas-snapshot-ack <id>")

// CheckBackupGate validates the gate and returns the reference recorded on each migration row.
// For --backup the caller creates the backup first and passes its id as BackupID.
func CheckBackupGate(in BackupGateInput, lookup func(id string) (BackupInfo, error), now time.Time) (string, error) {
	switch {
	case in.AtlasSnapshotAck != "":
		return "atlas:" + in.AtlasSnapshotAck, nil
	case in.BackupID != "":
		info, err := lookup(in.BackupID)
		if err != nil {
			return "", fmt.Errorf("backup %s: %w", in.BackupID, err)
		}
		if !info.Verified {
			return "", fmt.Errorf("backup %s is not verified", in.BackupID)
		}
		if now.Sub(info.CreatedAt) > MaxBackupAge {
			return "", fmt.Errorf("backup %s is older than %s", in.BackupID, MaxBackupAge)
		}
		return in.BackupID, nil
	case in.Production:
		return "", ErrNoBackupGate
	default:
		return "", nil // development: no gate
	}
}
