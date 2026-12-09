package database

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func TestAppPasswordStoreScopesCredentialsToAccount(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	alice, bob := NewUser("alice"), NewUser("bob")
	for _, user := range []*User{alice, bob} {
		if err := db.StoreUser(ctx, user); err != nil {
			t.Fatal(err)
		}
	}
	store := db.AppPasswords()
	phone := adminapi.AppPassword{ID: "one", Name: "phone", CreatedAt: time.Now().UTC()}
	if ok, err := store.Create(ctx, alice.ID, phone, "first-digest"); err != nil || !ok {
		t.Fatalf("create credential = %t, %v", ok, err)
	}
	if id, name, err := store.Lookup(ctx, alice.Username, "first-digest"); err != nil || id != phone.ID || name != phone.Name {
		t.Fatalf("lookup credential = %q, %q, %v", id, name, err)
	}
	if _, _, err := store.Lookup(ctx, bob.Username, "first-digest"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cross-account lookup error = %v", err)
	}
	if ok, err := store.Delete(ctx, bob.ID, phone.ID); err != nil || ok {
		t.Fatalf("cross-account revoke = %t, %v", ok, err)
	}
	if ok, err := store.Delete(ctx, alice.ID, phone.ID); err != nil || !ok {
		t.Fatalf("revoke credential = %t, %v", ok, err)
	}
	if _, _, err := store.Lookup(ctx, alice.Username, "first-digest"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("revoked credential lookup error = %v", err)
	}
}
