// Package schema declares the database schema version this build requires. It is deliberately
// tiny so the application can import it without compiling the migration code itself.
package schema

// RequiredSchemaVersion is the minimum applied migration version this build needs.
// /api/health/ready returns 503 schema_behind below it, so deploys must migrate first.
// A test in internal/migrate asserts it never exceeds the latest registered migration.
const RequiredSchemaVersion = 4
