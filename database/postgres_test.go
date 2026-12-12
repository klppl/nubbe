package database

import (
	"database/sql"
	"os"
	"testing"
)

// PostgreSQL version 0 schema. DO NOT EDIT.
const postgresV0Schema = `
CREATE TABLE "Config" (
	id SMALLINT PRIMARY KEY,
	version INTEGER NOT NULL,
	CHECK(id = 1)
);

INSERT INTO "Config" (id, version) VALUES (1, 1);

CREATE TABLE "User" (
	id SERIAL PRIMARY KEY,
	username VARCHAR(255) NOT NULL UNIQUE,
	password VARCHAR(255),
	admin BOOLEAN NOT NULL DEFAULT FALSE,
	realname VARCHAR(255)
);

CREATE TABLE "Network" (
	id SERIAL PRIMARY KEY,
	name VARCHAR(255),
	"user" INTEGER NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
	addr VARCHAR(255) NOT NULL,
	nick VARCHAR(255) NOT NULL,
	username VARCHAR(255),
	realname VARCHAR(255),
	pass VARCHAR(255),
	connect_commands VARCHAR(1023),
	sasl_mechanism VARCHAR(255),
	sasl_plain_username VARCHAR(255),
	sasl_plain_password VARCHAR(255),
	sasl_external_cert BYTEA DEFAULT NULL,
	sasl_external_key BYTEA DEFAULT NULL,
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	UNIQUE("user", addr, nick),
	UNIQUE("user", name)
);

CREATE TABLE "Channel" (
	id SERIAL PRIMARY KEY,
	network INTEGER NOT NULL REFERENCES "Network"(id) ON DELETE CASCADE,
	name VARCHAR(255) NOT NULL,
	key VARCHAR(255),
	detached BOOLEAN NOT NULL DEFAULT FALSE,
	detached_internal_msgid VARCHAR(255),
	relay_detached INTEGER NOT NULL DEFAULT 0,
	reattach_on INTEGER NOT NULL DEFAULT 0,
	detach_after INTEGER NOT NULL DEFAULT 0,
	detach_on INTEGER NOT NULL DEFAULT 0,
	UNIQUE(network, name)
);

CREATE TABLE "DeliveryReceipt" (
	id SERIAL PRIMARY KEY,
	network INTEGER NOT NULL REFERENCES "Network"(id) ON DELETE CASCADE,
	target VARCHAR(255) NOT NULL,
	client VARCHAR(255) NOT NULL DEFAULT '',
	internal_msgid VARCHAR(255) NOT NULL,
	UNIQUE(network, target, client)
);
`

func TestPostgresMigrations(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	sqlDB, err := openTempPostgresDB(source)
	if err != nil {
		t.Fatalf("openTempPostgresDB() failed: %v", err)
	}

	db := &PostgresDB{db: sqlDB, temp: true}
	defer db.Close()

	if _, err := db.db.Exec(postgresV0Schema); err != nil {
		t.Fatalf("DB.Exec() failed for v0 schema: %v", err)
	}

	if err := db.upgrade(); err != nil {
		t.Fatalf("PostgresDB.Upgrade() failed: %v", err)
	}

	// The migrated schema must support the latest columns.
	testServerOptionsRoundTrip(t, db)
	testNetworkTLSInsecureSkipVerifyRoundTrip(t, db)
	testNetworkProxyRoundTrip(t, db)
	testAwayFieldsRoundTrip(t, db)
	testBuffextrasRoundTrip(t, db)
	testPendingNetworkCertRoundTrip(t, db)
	testNetworkSTSRoundTrip(t, db)
	assertPostgresMessageIndexes(t, db.db)
}

func assertPostgresMessageIndexes(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	var count int
	if err := sqlDB.QueryRow(`SELECT COUNT(*) FROM pg_indexes WHERE lower(indexname) = 'messagetimeindex'`).Scan(&count); err != nil {
		t.Fatalf("query pg_indexes: %v", err)
	}
	if count != 1 {
		t.Fatalf("expected MessageTimeIndex to exist, count = %d", count)
	}
}

func TestPostgresNetworkTLSInsecureSkipVerify(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testNetworkTLSInsecureSkipVerifyRoundTrip(t, db)
}

func TestPostgresNetworkProxy(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testNetworkProxyRoundTrip(t, db)
}

func TestPostgresAwayFieldsRoundTrip(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testAwayFieldsRoundTrip(t, db)
}

func TestPostgresBuffextrasRoundTrip(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testBuffextrasRoundTrip(t, db)
}

func TestPostgresUserCreatedAt(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testUserCreatedAt(t, db)
}

func TestPostgresDebugTargets(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}

	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatalf("OpenTempPostgresDB() failed: %v", err)
	}
	defer db.Close()

	testDebugTargets(t, db)
}

func TestPostgresServerOptions(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testServerOptionsRoundTrip(t, db)
}
