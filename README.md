# gonext

A Luma-style event platform. The pages are built with Next.js 16 (App Router, Cache Components). The backend is written as **Go route handlers** (`experimental.goRoutes`) on MongoDB, and payments go through Cashfree.

| Document | Covers |
|---|---|
| [SECURITY.md](SECURITY.md) | Threat model, controls, database users, findings |
| [docs/migrations.md](docs/migrations.md) | The schema change system and the expand/contract rules |
| [docs/backups.md](docs/backups.md) | Backup strategy, the restore path, retention, key custody |
| [docs/runbooks/](docs/runbooks/) | Restore and cutover, Atlas point-in-time restore |
| [docs/ca-review.md](docs/ca-review.md) | Open accounting questions |

## Requirements

- Node 20+, Go 1.24+ (1.27 tested), Docker
- MongoDB Database Tools (`mongodump`/`mongorestore`), for the backup and restore CLIs only

## Local setup

```bash
# 1. Infrastructure: MongoDB replica set (auth) on :27027 and an S3 stand-in on :9100
docker compose -f docker-compose.dev.yml up -d

# 2. Go dependencies (builds never download modules)
go mod download

# 3. Schema, app database user and first super-admin
export MIGRATE_MONGODB_URI="mongodb://migrator:migratordev@localhost:27027/gonext?authSource=gonext&directConnection=true"
go run ./cmd/migrate up
openssl rand -hex 24 | tee /dev/stderr | go run ./cmd/migrate app-user --password-stdin   # note the password
winpty go run ./cmd/seed     # interactive (use plain `go run` outside Git Bash)

# 4. App environment
cp .env.example .env.local   # fill in the app password, CRON_SECRET and REVALIDATE_SECRET
go run ./cmd/ops media init-bucket   # creates the image bucket (reads the MEDIA_* variables)
# Payments: CASHFREE_MODE=mock runs the whole ticket flow locally with a simulated gateway (the
# order page shows "Pay successfully / Fail / Close" buttons). For Cashfree's sandbox set
# CASHFREE_MODE=sandbox with sandbox keys; webhooks need a public https URL (e.g. a tunnel),
# otherwise the reconcile cron and the order page's polling settle orders.

# 5. Run
npm run dev
curl http://localhost:3000/api/health/ready
```

## Tests

```bash
go test ./...                                   # unit tests

# Integration tests run against the dev stack:
export GONEXT_IT_MONGO_URI="mongodb://root:rootdev@localhost:27027/?authSource=admin&directConnection=true"
export GONEXT_IT_S3_ENDPOINT=http://localhost:9100 GONEXT_IT_S3_ACCESS_KEY=backupdev GONEXT_IT_S3_SECRET_KEY=backupdev-secret
export GONEXT_IT_MEDIA_ACCESS_KEY=mediadev GONEXT_IT_MEDIA_SECRET_KEY=mediadev-secret   # bucket-scoping test
go test -count=1 -p 1 ./...   # -p 1: the backup test dumps the whole deployment

npx next build                                  # must pass at the end of every phase
```

## Layout

```text
internal/   Go packages: config, db, httpx (request pipeline), migrate, backup, doctor, cron, …
cmd/        Ops CLIs: migrate, seed, backup, restore (and the weekly drill), doctor, ops, purge-payloads
src/app/    Next.js pages and Go/TS route handlers (src/app/api/**/route.go)
dev/        Dev-only Mongo init scripts and S3 config
```

## Production

Deploying and running gonext: [docs/deployment.md](docs/deployment.md) (topology, database users, configuration, deploy order, scheduled jobs, launch checklist). Security model and decisions: [SECURITY.md](SECURITY.md). Backups and restores: [docs/backups.md](docs/backups.md), [docs/runbooks/](docs/runbooks/).

## Operations endpoints

| Endpoint | Purpose |
|---|---|
| `GET /api/health` | Liveness |
| `GET /api/health/ready` | Config valid, MongoDB reachable, schema ≥ `RequiredSchemaVersion` (503 `schema_behind` otherwise) |
| `POST /api/ops/cron` | `Authorization: Bearer $CRON_SECRET`, called every 1–5 minutes by an external scheduler |
| `POST /api/ops/revalidate` | TypeScript route, `x-revalidate-secret`, called by Go services to refresh cached pages |
| `GET /api/ops/bypass?token=…` | Sets the maintenance bypass cookie, for operator smoke tests |
