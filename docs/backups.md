# Backups

## Strategy

| Layer | Where | RPO | RTO |
|---|---|---|---|
| **Primary:** Atlas continuous cloud backup with point-in-time restore | Atlas deployments | ≤ 1 min | ≤ 2 h |
| **Secondary:** `cmd/backup`, an encrypted logical backup stored off-site | every deployment, including self-hosted | 6 h (scheduled), plus one before every migration | depends on size; the weekly drill records the actual RTO |

**No schema changes during a dump.** A whole-deployment `mongodump --oplog` taken while databases or collections are being created or dropped can produce an archive whose oplog replay fails with `NamespaceNotFound` (seen in Phase 3 when integration-test packages ran in parallel against the dev cluster). On the dedicated production cluster the app never creates or drops collections; only migrations do, and they run *after* their backup. If a restore fails this way, take a new backup and restore that. Run the integration tests with `go test -p 1` so the backup test doesn't overlap other packages.

**Images are not in these backups.** Event cover images live in the media bucket (`MEDIA_S3_*`), not in MongoDB. Protect that bucket with the storage provider's own tools: object versioning plus cross-region replication or a scheduled bucket copy. Objects are immutable and never deleted by the app (except unattached uploads after an hour), so versioning costs little. After a database restore, `media` rows point at keys that must still exist in the bucket.

**Deployment requirement:** the app runs on its **own** replica set or Atlas cluster, shared with nothing else. Backups dump the whole deployment, and the restore copies the app database out of it.

## How `cmd/backup create` works

```text
mongodump --config=<0600 temp file holding the URI> --oplog --archive --gzip
   → age encryption to BACKUP_AGE_RECIPIENT (public key)
   → SHA-256 + byte count computed on the encrypted stream
   → S3 multipart upload: <prefix><backupId>.archive.gz.age
   → <prefix><backupId>.manifest.json
   → re-download the object, compare size and SHA-256 → manifest.verified = true
   → backups row in the app database (backup user: insert-only on `backups`)
```

- **Flags:** `--oplog --archive --gzip`, a whole-deployment dump. `--oplog` requires a whole-deployment dump, so `--db` and `--nsInclude` can't be used. `admin`, `local` and `config` follow the Database Tools defaults: `local` is never dumped, and `admin` (users and roles) is included.
- **Credentials:** connection strings go to the tools through a temporary `--config` file and never appear on the command line, so they don't show up in process listings.
- **Manifest:** contains `backupId` (ULID), `createdAt`, `reason`, `dbName`, `schemaVersion`, `gitSha`, tool versions, approximate per-collection counts (taken just before the dump), `sizeBytes`, `sha256` (of the encrypted object), `encryption: age`, `oplog: true` and `verified`.
- **Backup user:** has the built-in `backup` role **at cluster scope**, which `--oplog` requires, plus `find` and `insert` on `<db>.backups`.

## Restore path (verified in Phase 0)

The plan's preferred path was a single `mongorestore --oplogReplay` with `--nsFrom/--nsTo` renaming. **MongoDB Database Tools 100.16 refuses this:**

```text
Failed: cannot use --oplogReplay with includes specified
Failed: cannot use --oplogReplay with excludes specified
Failed: cannot use --oplogReplay with namespace renames specified
```

So `cmd/restore` uses the documented fallback, which is tested end to end in `internal/backup/integration_test.go`:

1. Download the encrypted object to a temporary file and check its size and SHA-256 against the manifest **before decrypting anything**.
2. Decrypt with `BACKUP_AGE_IDENTITY_FILE`.
3. `mongorestore --archive --gzip --oplogReplay` into a **scratch mongod**. This is either `RESTORE_SCRATCH_URI` or a throwaway `docker run --rm mongo:8.0` bound to `127.0.0.1` on a free port. The result is a consistent copy of the whole deployment at the dump's end time.
4. `mongodump --db <db> --archive` from the scratch instance is piped into `mongorestore --archive --nsFrom '<db>.*' --nsTo '<target>.*'` on the target, adding `--nsInclude '<db>.<coll>'` for a partial restore and `--drop` only with the explicit overwrite flags.
5. Write `system.maintenance = {enabled: true, message: "Restoring", by: "restore"}` in the target.
6. Re-apply the `gonextApp` role. Roles do not survive a database rename.
7. Run `migrate verify` and `doctor --restored` on the target, compare counts with the manifest, and print a report.

A restore into a non-empty database is refused unless `--into-existing --i-understand-this-overwrites` is passed. **The running app is never switched over by the tool**; see `runbooks/restore.md`.

## Commands

```bash
go run ./cmd/backup create --reason "scheduled"
go run ./cmd/backup list
go run ./cmd/backup verify <backupId>     # integrity → decrypt → mongorestore --dryRun
go run ./cmd/backup prune [--dry-run]
go run ./cmd/restore <backupId> [--target-db NAME] [--collections a,b]
```

## Retention (grandfather-father-son)

| Tier | Kept |
|---|---|
| 6-hourly | 4 |
| Daily (UTC day) | 14 |
| Weekly (ISO week) | 8 |
| Monthly | 12 |

- Each tier keeps the **newest verified** backup of each of its most recent periods.
- The newest verified backup is never deleted.
- Unverified backups are kept for 24 h, in case an upload is still being verified, and then deleted.
- `prune --dry-run` shows the plan before deleting anything.

## Scheduling

Schedule these from an **ops host or CI runner**, never from the app, because the app has no guaranteed background work:

| When | Command | Alerts on failure |
|---|---|---|
| Every 6 h | `cmd/backup create --reason scheduled` | `backup_failed` |
| Hourly | `cmd/backup check --max-age 7h`: the newest **verified** backup must be under 7 h old | `backup_stale` |
| Daily | `cmd/backup prune` | — (non-zero exit) |
| Weekly | `cmd/restore drill`: restores the newest verified backup into `<db>_drill_<time>`, runs `migrate verify` and `doctor --restored`, prints the restore time, then drops the drill database and its role | `restore_drill_failed` |

Alerts go to `ALERT_WEBHOOK_URL` (and Sentry when `SENTRY_DSN` is set). Keep each run's output: the drill's `DRILL OK … restore=… total=…` line is the RTO evidence. In the Phase 7 dev drill, a 54 KB backup restored and passed every strict check in 9 s.

Example crontab on the ops host (each line loads that job's environment from a root-only file):

```cron
0 */6 * * *  cd /opt/gonext && . ./ops-backup.env  && ./bin/backup create --reason scheduled
15 * * * *   cd /opt/gonext && . ./ops-backup.env  && ./bin/backup check --max-age 7h
30 3 * * *   cd /opt/gonext && . ./ops-backup.env  && ./bin/backup prune
0 4 * * 0    cd /opt/gonext && . ./ops-restore.env && ./bin/restore drill
```

The drill needs the age identity, so it runs where restores run (`ops-restore.env`), never on an app server.

## Key custody and personal data

- **Public key:** `BACKUP_AGE_RECIPIENT` is public and lives on the backup host.
- **Private key:** the age identity is kept **offline or in a secrets manager**. It is needed only on the host doing the restore and **never** on app servers.
- **Bucket:** in a separate account or project. The app servers have no credentials for it. The backup host's credentials can write but should not be able to delete; give pruning its own credential where the provider supports it.
- **Personal data:** backups contain it (DPDP). Access to the bucket and the identity is logged, and the retention table above is the documented retention period.

## Dev stack

`docker-compose.dev.yml` runs MongoDB 8.0 as a single-node replica set with auth on port 27027, and **SeaweedFS** as the S3 stand-in on port 9100. MinIO images are no longer publicly pullable from Docker Hub or Quay. The S3 client code is provider-agnostic.
