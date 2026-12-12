//go:build !nosqlite

package msgstore

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
)

func BenchmarkDBStoreAppendSqlite(b *testing.B) {
	path := filepath.Join(b.TempDir(), "bench.db")
	db, err := database.OpenSqliteDB(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	ctx := context.Background()
	user := &database.User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		b.Fatal(err)
	}
	net := database.NewNetwork("ircs://irc.example.org")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		b.Fatal(err)
	}
	store := NewDBStore(db)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msg := &irc.Message{
			Tags:    irc.Tags{"time": base.Add(time.Duration(i) * time.Millisecond).Format("2006-01-02T15:04:05.000Z")},
			Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
			Command: "PRIVMSG",
			Params:  []string{"#bench", fmt.Sprintf("hello benchmark message number %d", i)},
		}
		if _, err := store.Append(ctx, net, "#bench", msg); err != nil {
			b.Fatal(err)
		}
	}
}
