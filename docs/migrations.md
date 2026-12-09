# Database migrations

Every schema change goes through versioned code in `internal/migrate`. This covers indexes, `$jsonSchema` validators, roles, backfills and renames. The application never creates schema objects itself: its database role has no `createIndex` or `collMod`.

## Commands

All commands connect as the **migrator** user (`MIGRATE_MONGODB_URI`) to `MONGODB_DB`.

| Command | What it does |
|---|---|
| `go run ./cmd/migrate status` | Lists applied, pending and failed migrations. Also shows checksum drift and the current lock holder. |
| `go run ./cmd/migrate plan` | Dry run. Prints the index, validator and role changes each pending migration would make, and how many documents a data migration would scan. Warns when a non-Contract migration tightens a validator. |
| `go run ./cmd/migrate up [--to N]` | Applies pending migrations in order and stops at the first failure. In production it needs a backup gate (see below). |
| `go run ./cmd/migrate verify` | Re-runs `Verify` for every applied migration: indexes, validators and roles must match their specs. |
| `go run ./cmd/migrate unlock --force` | Clears a stale lock. The action is logged. |
| `go run ./cmd/migrate new <name> [--kind schema\|data\|contract]` | Scaffolds `internal/migrate/mNNNN_<name>.go`. |
| `go run ./cmd/migrate roles [--apply]` | Prints the `gonextApp` role and the database users table. `--apply` upserts the role, for example into a restored database. |
| `echo "$PW" \| go run ./cmd/migrate app-user --password-stdin` | Creates or updates the `app` user, bound only to `gonextApp`. |

`cmd/seed` runs `migrate up` first in development. In production it refuses to run unless the schema is already current.

## Guarantees

- **Forward-only.** To undo a change, write a new migration. For a disaster, restore a backup.
- **One runner at a time.** The lease `locks{_id:"migrate"}` is renewed every 10 s. A second runner exits with `migration in progress by <holder> since <time>`.
- **Checksums.** The SHA-256 of each migration's source file is embedded at build time with line endings normalised. If an applied migration's file changes, `up` refuses to run. `--allow-checksum-drift <v>` exists for documented emergencies only, and each use is appended to the row's `driftLog`.
- **Idempotent and resumable.** Every helper compares the current state with the target before acting, so re-running a `done` migration does nothing and a `failed` or `running` one resumes. Data migrations save an `_id` cursor after every batch.
- **Recorded permanently.** `schema_migrations` stores the name, checksum, kind, status, timings, `appliedBy`, `gitSha`, `backupRef`, `progress` and `error`. The app user can only read it.

## Writing a migration

Only use the helpers. Each of them also works in dry-run mode.

| Helper | Use |
|---|---|
| `EnsureCollection(spec)` | Creates the collection with its validator, then reconciles the validator and indexes. |
| `SetValidator` | Applies a `$jsonSchema` validator with `validationLevel: moderate` and `validationAction: error`. |
| `CreateIndexIfMissing` | Creates an index. If an index with the same name but a different spec exists, it errors. |
| `ReplaceIndex(old, newSpec)` | Builds the new index under a **new name**, verifies it, then drops the old one. Never drop first. |
| `DropIndexIfExists` | Contract migrations only. |
| `RoleUpsert` | Makes a custom role's privileges exactly equal to the spec. |
| `BatchUpdate` | Data migrations. Batches of 500 by `_id`, a per-batch deadline, a cursor saved after each batch, throttled with `--throttle` (default 50 ms). Never use a single `updateMany` over a large collection. |

**Append-only collections** (`event_revisions`, `payment_events`, `audit_logs`) are never rewritten, and `BatchUpdate` refuses them. Their documents carry `schemaV`, and readers handle every version.

**Verify after evolution.** When a later migration changes a collection's validator or adds
indexes, earlier migrations' `Verify` must not assert the superseded validator: only the latest
migration that sets a validator verifies it (earlier ones verify existence and their own indexes).

## Expand / contract

Breaking changes are spread over releases so that every running app version can work with the database at every step.

1. **Expand (release N).** A `KindSchema` migration adds the new optional field or index. The code writes both the old and new shapes and reads either.
2. **Backfill.** A `KindData` migration fills in the new field for existing documents.
3. **Switch (release N+1).** The code reads and writes only the new shape.
4. **Contract (release N+2).** A `KindContract` migration removes the old field or index, or tightens the validator. The runner refuses it unless `--contract` is passed **and** every live instance in `app_instances` (heartbeat in the last 10 minutes) runs `MinAppVersion` or later.

Each build declares `schema.RequiredSchemaVersion`. `GET /api/health/ready` returns `503 schema_behind` while the database is below it, so **a deploy always migrates first**.

### Validator rules in rolling deploys

- **Expand migrations** may only add optional properties or widen enums and types.
- **Contract changes** include adding a field to `required`, narrowing an enum and tightening a type. They are allowed only once every running version writes the field.
- `migrate plan` and `migrate up` print a warning when a non-Contract migration tightens a validator.

### Worked example: rename `users.phone` → `users.phoneE164`

| Release | Migration | Code |
|---|---|---|
| N | `m0010_users_phone_e164` (schema): adds optional `phoneE164` to the validator and an index `users_phone_e164`. | Writes both `phone` and `phoneE164`. Reads `phoneE164 ?? phone`. |
| N | `m0011_backfill_phone_e164` (data): `BatchUpdate` over `users` where `phoneE164` does not exist, setting it to the normalised `phone`. | — |
| N+1 | — | Reads and writes only `phoneE164`. Deployed everywhere. `app_instances` shows only N+1 or later. |
| N+2 | `m0012_drop_users_phone` (contract, `MinAppVersion: "N+1"`): `BatchUpdate` with `$unset: {phone: ""}`, drops the old index, and marks `phoneE164` as required in the validator. | — |

Running `m0012` without `--contract`, or while an instance still runs release N, is refused.

## Production backup gate

With `APP_ENV=production`, `migrate up` requires one of the following. The reference is recorded on every migration row (`backupRef`).

- `--backup`: takes a backup now (`cmd/backup create --reason "pre-migrate vN"`) and waits for it to be verified.
- `--backup-id <id>`: a **verified** backup less than 1 hour old.
- `--atlas-snapshot-ack <snapshotId>`: an Atlas snapshot, recorded as `atlas:<id>`.

## Phase 0 notes

- The planned separate `m0002_split_system` migration was folded into `m0001_init` before the first deploy, since no production data existed. `system` (read-only for the app) and `app_instances` (read/write) were created separately from the start.
- `m0002_users` exists in Phase 0 because `cmd/seed` creates the first super-admin. Phase 1 extends its validator with optional properties only.
- The `gonextApp` role grants `insert` on `counters` as well as `find` and `update`, because an upsert that creates the first counter of a financial year needs `insert`. Documents in `counters` are never removed.
