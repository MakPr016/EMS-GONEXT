package db

// Collection names. Every collection is created, validated and indexed by a migration
// (internal/migrate); the application never creates schema objects itself.
const (
	CollSchemaMigrations = "schema_migrations"
	CollLocks            = "locks"
	CollRateLimits       = "rate_limits"
	CollSystem           = "system"
	CollAppInstances     = "app_instances"
	CollAuditLogs        = "audit_logs"
	CollBackups          = "backups"

	CollUsers          = "users"
	CollEventMembers   = "event_members"
	CollSessions       = "sessions"
	CollEmailTokens    = "email_tokens"
	CollEvents         = "events"
	CollEventRevisions = "event_revisions"
	CollOrders         = "orders"
	CollPaymentEvents  = "payment_events"
	CollTickets        = "tickets"
	CollInvoices       = "invoices"
	CollReceipts       = "receipts"
	CollCounters       = "counters"
	CollOutbox         = "outbox"
	CollJobs           = "jobs"
	CollStatsCache     = "stats_cache"
	CollMedia          = "media"
	CollCfMock         = "cf_mock"
)

// SystemMaintenanceID is the _id of the maintenance flag document in `system`.
const SystemMaintenanceID = "maintenance"
