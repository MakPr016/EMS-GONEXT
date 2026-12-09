// DEV-ONLY bootstrap of the operational database users (see plan: "Database users").
// The application user `app` is created later by `go run ./cmd/migrate app-user`, because its
// custom role `gonextApp` is defined by migration m0001.
const appDb = db.getSiblingDB("gonext");
const adminDb = db.getSiblingDB("admin");

// Lets cmd/backup record a row in gonext.backups.
appDb.createRole({
  role: "gonextBackupMeta",
  privileges: [{ resource: { db: "gonext", collection: "backups" }, actions: ["find", "insert"] }],
  roles: [],
});
// Payload-retention purge only.
appDb.createRole({
  role: "gonextMaint",
  privileges: [{ resource: { db: "gonext", collection: "payment_events" }, actions: ["find", "update"] }],
  roles: [],
});

appDb.createUser({
  user: "migrator",
  pwd: "migratordev",
  roles: [
    { role: "readWrite", db: "gonext" },
    { role: "dbAdmin", db: "gonext" },
    { role: "userAdmin", db: "gonext" },
  ],
});
appDb.createUser({ user: "doctor", pwd: "doctordev", roles: [{ role: "read", db: "gonext" }] });
appDb.createUser({ user: "maint", pwd: "maintdev", roles: [{ role: "gonextMaint", db: "gonext" }] });

// Cluster-scope backup role is required by `mongodump --oplog`.
adminDb.createUser({
  user: "backup",
  pwd: "backupdev",
  roles: [{ role: "backup", db: "admin" }, { role: "gonextBackupMeta", db: "gonext" }],
});
// Restorer: restore into any target database (dev). In production scope it to the restore cluster.
adminDb.createUser({
  user: "restorer",
  pwd: "restorerdev",
  roles: [{ role: "restore", db: "admin" }, { role: "readWriteAnyDatabase", db: "admin" }, { role: "dbAdminAnyDatabase", db: "admin" }, { role: "userAdminAnyDatabase", db: "admin" }],
});
