package database

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"gopkg.in/irc.v4"
)

func testListMessagePage(t *testing.T, db Database) {
	t.Helper()
	ctx := context.Background()
	user := &User{Username: "pageuser"}
	if err := db.StoreUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	net := NewNetwork("ircs://irc.example.org")
	if err := db.StoreNetwork(ctx, user.ID, net); err != nil {
		t.Fatal(err)
	}
	same := time.Now().UTC().Truncate(time.Millisecond)
	var msgs []*irc.Message
	for i := range 10 {
		at := same
		if i == 0 {
			at = same.Add(-time.Second)
		}
		msgs = append(msgs, &irc.Message{
			Tags:    irc.Tags{"time": at.Format("2006-01-02T15:04:05.000Z")},
			Prefix:  &irc.Prefix{Name: "carol"},
			Command: "PRIVMSG",
			Params:  []string{"#tie", fmt.Sprintf("m%d", i)},
		})
	}
	if _, err := db.StoreMessages(ctx, net.ID, "#tie", msgs); err != nil {
		t.Fatal(err)
	}

	var got []string
	opts := MessagePageOptions{Limit: 3}
	for range 10 {
		rows, err := db.ListMessagePage(ctx, net.ID, "#tie", &opts)
		if err != nil {
			t.Fatal(err)
		}
		for i := len(rows) - 1; i >= 0; i-- {
			got = append([]string{rows[i].Msg.Params[1]}, got...)
		}
		if len(rows) < opts.Limit {
			break
		}
		if !rows[0].Time.Equal(same) && rows[0].Msg.Params[1] != "m0" {
			t.Fatalf("row time = %v, want %v", rows[0].Time, same)
		}
		opts.BeforeTime, opts.BeforeID = rows[0].Time, rows[0].ID
	}
	if fmt.Sprint(got) != "[m0 m1 m2 m3 m4 m5 m6 m7 m8 m9]" {
		t.Fatalf("pages = %v", got)
	}
}

func TestSqliteListMessagePage(t *testing.T) {
	db, err := OpenTempSqliteDB()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testListMessagePage(t, db)
}

func TestPostgresListMessagePage(t *testing.T) {
	source, ok := os.LookupEnv("NUBBE_TEST_POSTGRES")
	if !ok {
		t.Skip("set NUBBE_TEST_POSTGRES to a connection string to execute PostgreSQL tests")
	}
	db, err := OpenTempPostgresDB(source)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	testListMessagePage(t, db)
}
