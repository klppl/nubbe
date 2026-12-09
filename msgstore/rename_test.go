package msgstore

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

func TestFSRenameTarget(t *testing.T) {
	root := t.TempDir()
	user := &database.User{ID: 1, Username: "alice", HistoryID: "u1"}
	network := &database.Network{ID: 1, HistoryID: "n1"}
	ms := NewFSStore(root, user)
	defer ms.Close()
	ctx := context.Background()
	appendAt := func(entity string, at time.Time) {
		t.Helper()
		msg := &irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(at)},
			Prefix:  &irc.Prefix{Name: "carol"},
			Command: "PRIVMSG",
			Params:  []string{entity, "hi"},
		}
		if _, err := ms.Append(ctx, network, entity, msg); err != nil {
			t.Fatal(err)
		}
	}
	day1 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.Local)
	day2 := day1.AddDate(0, 0, 1)
	dir := func(entity string) string { return filepath.Join(ms.root, network.HistoryID, EscapeFilename(entity)) }

	appendAt("#a", day1)
	if err := ms.RenameTarget(ctx, network, "#a", "#b"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir("#a")); !os.IsNotExist(err) {
		t.Fatalf("old directory kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir("#b"), "2026-12-01.log")); err != nil {
		t.Fatal(err)
	}

	// Merge: day2 moves, the day both have stays.
	appendAt("#c", day1)
	appendAt("#c", day2)
	if err := ms.RenameTarget(ctx, network, "#c", "#b"); err == nil {
		t.Fatal("conflicting day not reported")
	}
	if _, err := os.Stat(filepath.Join(dir("#b"), "2026-12-02.log")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir("#c"), "2026-12-01.log")); err != nil {
		t.Fatal(err)
	}
	// Appending after a rename opens the new location.
	appendAt("#b", day2.Add(time.Hour))
	if err := ms.RenameTarget(ctx, network, "#missing", "#x"); err != nil {
		t.Fatal(err)
	}
}
