package database

import (
	"os"
	"testing"
)

func TestAccountConfigTransactionRollsBack(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		db, err := OpenTempSqliteDB()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		testAccountConfigRollback(t, db)
	})
	t.Run("PostgreSQL", func(t *testing.T) {
		source := os.Getenv("NUBBE_TEST_POSTGRES")
		if source == "" {
			t.Skip("set NUBBE_TEST_POSTGRES to run PostgreSQL tests")
		}
		db, err := OpenTempPostgresDB(source)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		testAccountConfigRollback(t, db)
	})
}

func testAccountConfigRollback(t *testing.T, db Database) {
	t.Helper()
	ctx := t.Context()
	record := NewUser("alice")
	if err := db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	message := "away change"
	network := NewNetwork("ircs://example.org")
	settings := []PluginData{{Plugin: "example", Key: "enabled", Value: "true"}}
	plan := AccountConfigImport{
		Profile: UserUpdate{AwayMessage: &message},
		Networks: []ConfigImportNetwork{{
			Network:  *network,
			Channels: []Channel{{Name: "#same"}, {Name: "#same"}},
		}},
		Settings: settings,
	}
	if err := db.ImportAccountConfig(ctx, record.ID, &plan); err == nil {
		t.Fatal("duplicate channels did not abort the transaction")
	}
	networks, err := db.ListNetworks(ctx, record.ID)
	if err != nil || len(networks) != 0 {
		t.Fatalf("networks after rollback: %+v, %v", networks, err)
	}
	stored, err := db.GetUser(ctx, record.Username)
	if err != nil || stored.AwayMessage != "" {
		t.Fatalf("modified away profile after rollback: %+v, %v", stored, err)
	}
	pluginData, err := db.ListPluginData(ctx, record.ID)
	if err != nil || len(pluginData) != 0 {
		t.Fatalf("plugin data after rollback: %+v, %v", pluginData, err)
	}
}
