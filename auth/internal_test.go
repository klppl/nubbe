package auth

import (
	"context"
	"testing"

	"github.com/klppl/nubbe/database"
	"golang.org/x/crypto/bcrypt"
)

type resetDuringUserRead struct {
	database.Database
	newHash string
}

func (db resetDuringUserRead) GetUser(ctx context.Context, username string) (*database.User, error) {
	record, err := db.Database.GetUser(ctx, username)
	if err != nil {
		return nil, err
	}
	current := *record
	current.Password = db.newHash
	return record, db.Database.StoreUser(ctx, &current)
}

func TestPasswordUpgradePreservesConcurrentReset(t *testing.T) {
	if !database.SqliteEnabled {
		t.Skip("SQLite disabled")
	}
	db, err := database.OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	record := database.NewUser("alice")
	cheapHash, err := bcrypt.GenerateFromPassword([]byte("old-password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	record.Password = string(cheapHash)
	if err := db.StoreUser(ctx, record); err != nil {
		t.Fatal(err)
	}
	// The initial read sees the old hash, while the database already holds the reset.
	if err := record.SetPassword("new-password"); err != nil {
		t.Fatal(err)
	}
	err = NewInternal().Plain.AuthPlain(ctx, resetDuringUserRead{db, record.Password}, "alice", "old-password")
	if err == nil {
		t.Error("authentication accepted the superseded password")
	}
	got, err := db.GetUser(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.Password != record.Password {
		t.Fatal("hash upgrade overwrote the new password")
	}
}
