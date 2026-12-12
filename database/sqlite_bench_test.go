//go:build !nosqlite

package database

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

func setupBenchSqliteDB(b *testing.B) (Database, int64) {
	b.Helper()
	path := filepath.Join(b.TempDir(), "bench.db")
	db, err := OpenSqliteDB(path)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { db.Close() })

	ctx := context.Background()
	user := &User{Username: "alice"}
	if err := db.StoreUser(ctx, user); err != nil {
		b.Fatal(err)
	}
	net := NewNetwork("ircs://irc.example.org")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		b.Fatal(err)
	}
	return db, net.ID
}

func makeBenchMessage(i int) *irc.Message {
	t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * time.Millisecond)
	return &irc.Message{
		Tags:    irc.Tags{"time": t.Format("2006-01-02T15:04:05.000Z")},
		Prefix:  &irc.Prefix{Name: "bob", User: "bob", Host: "example.org"},
		Command: "PRIVMSG",
		Params:  []string{"#bench", fmt.Sprintf("hello benchmark message number %d", i)},
	}
}

func BenchmarkSqliteStoreMessagesSingle(b *testing.B) {
	db, netID := setupBenchSqliteDB(b)
	ctx := context.Background()
	msgs := make([]*irc.Message, 1)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msgs[0] = makeBenchMessage(i)
		if _, err := db.StoreMessages(ctx, netID, "#bench", msgs); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSqliteStoreMessagesBatch100(b *testing.B) {
	db, netID := setupBenchSqliteDB(b)
	ctx := context.Background()
	batch := make([]*irc.Message, 100)
	for i := range batch {
		batch[i] = makeBenchMessage(i)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := db.StoreMessages(ctx, netID, "#bench", batch); err != nil {
			b.Fatal(err)
		}
	}
}
