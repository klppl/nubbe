package msgstore

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/xirc"
)

func TestDeleteMessagesBefore(t *testing.T) {
	root := t.TempDir()
	entityDir := filepath.Join(root, "testuser", "testnet", "testchan")
	if err := os.MkdirAll(entityDir, 0o750); err != nil {
		t.Fatal(err)
	}

	// Add a log file older than the cutoff which should be deleted
	beforeFile := filepath.Join(entityDir, "2020-01-01.log")
	if err := os.WriteFile(beforeFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Add a log file on the cutoff date which should be kept
	cutoffFile := filepath.Join(entityDir, "2026-01-15.log")
	if err := os.WriteFile(cutoffFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Add a newer log file after the cutoff which should be kept
	afterFile := filepath.Join(entityDir, "2026-01-16.log")
	if err := os.WriteFile(afterFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Add a future log file which should also be kept
	futureFile := filepath.Join(entityDir, "2030-12-31.log")
	if err := os.WriteFile(futureFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Add a non-log file to ensure only log files are considered
	nonLogFile := filepath.Join(entityDir, "2020-01-01.txt")
	if err := os.WriteFile(nonLogFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Delete files before the cutoff date
	before := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	if err := DeleteMessagesBefore(root, before); err != nil {
		t.Fatal(err)
	}

	// Verify the old log file was removed
	if _, err := os.Stat(beforeFile); !os.IsNotExist(err) {
		t.Error("expected old file to be deleted")
	}

	// Verify the cutoff-date log file was kept
	if _, err := os.Stat(cutoffFile); err != nil {
		t.Error("expected cutoff date file to still exist")
	}

	// Verify the newer log file was kept
	if _, err := os.Stat(afterFile); err != nil {
		t.Error("expected recent file to still exist")
	}

	// Verify the future log file was kept
	if _, err := os.Stat(futureFile); err != nil {
		t.Error("expected future file to still exist")
	}

	// Verify non-log files were kept
	if _, err := os.Stat(nonLogFile); err != nil {
		t.Error("expected non-log file to still exist")
	}

	// Verify the directory remains because it still contains files
	if _, err := os.Stat(entityDir); err != nil {
		t.Error("expected directory with remaining files to still exist")
	}
}

func TestDeleteMessagesBeforeCleansUpEmptyDirs(t *testing.T) {
	root := t.TempDir()
	emptyDir := filepath.Join(root, "user1", "network1", "channel")
	if err := os.MkdirAll(emptyDir, 0o750); err != nil {
		t.Fatal(err)
	}

	// Add an expired log file so the directory becomes empty after deletion
	expiredFile := filepath.Join(emptyDir, "2020-01-01.log")
	if err := os.WriteFile(expiredFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Create another directory with a newer log file that should be kept
	nonEmptyDir := filepath.Join(root, "user2", "network2", "channel")
	if err := os.MkdirAll(nonEmptyDir, 0o750); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(nonEmptyDir, "2026-01-16.log")
	if err := os.WriteFile(keepFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	// Delete files before the cutoff date
	before := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	if err := DeleteMessagesBefore(root, before); err != nil {
		t.Fatal(err)
	}

	// Verify the expired file was removed
	if _, err := os.Stat(expiredFile); !os.IsNotExist(err) {
		t.Error("expected expired file to be deleted")
	}

	// Verify the directory with expired file was removed once it became empty
	if _, err := os.Stat(emptyDir); !os.IsNotExist(err) {
		t.Error("expected empty nested directory to be removed")
	}

	// Verify empty parent directories are also removed
	if _, err := os.Stat(filepath.Join(root, "user1")); !os.IsNotExist(err) {
		t.Error("expected empty parent directory to be removed")
	}

	// Verify the directory with a remaining log file still exists
	if _, err := os.Stat(nonEmptyDir); err != nil {
		t.Error("expected non-empty directory to still exist")
	}

	// Verify the non-expired log file still exists
	if _, err := os.Stat(keepFile); err != nil {
		t.Error("expected file in non-empty directory to still exist")
	}

	// Verify the root directory itself is never removed
	if _, err := os.Stat(root); err != nil {
		t.Error("expected root directory to still exist")
	}
}

func TestDeleteMessagesBeforeReportsCleanupErrors(t *testing.T) {
	root := t.TempDir()
	emptyDir := filepath.Join(root, "user1", "network1", "channel")
	if err := os.MkdirAll(emptyDir, 0o750); err != nil {
		t.Fatal(err)
	}

	expiredFile := filepath.Join(emptyDir, "2020-01-01.log")
	if err := os.WriteFile(expiredFile, []byte("test"), 0o640); err != nil {
		t.Fatal(err)
	}

	blockedDir := filepath.Join(root, "user1", "network1")
	if err := os.Chmod(blockedDir, 0o550); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(blockedDir, 0o750)

	before := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	err := DeleteMessagesBefore(root, before)
	if err == nil {
		t.Fatal("expected cleanup error")
	}

	if !errors.Is(err, ErrCleanup) {
		t.Fatalf("expected cleanup error, got %v", err)
	}

	if _, err := os.Stat(expiredFile); !os.IsNotExist(err) {
		t.Error("expected expired file to be deleted")
	}

	if _, err := os.Stat(emptyDir); err != nil {
		t.Error("expected empty directory to remain when cleanup fails")
	}
}

func TestDeleteMessagesBeforeKeepsUnmanagedLogs(t *testing.T) {
	root := t.TempDir()
	names := []string{
		"2020-01-01.log",
		"unrelated/2020-01-01.log",
		"user/net/channel/sub/2020-01-01.log",
		"user/net/channel/2020-01-01.backup.log",
		"user/net/channel/2020-02-31.log",
		".nubbe-deleted@random/history/net/channel/2020-01-01.log",
	}
	for _, name := range names {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("history"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cutoff := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := DeleteMessagesBefore(root, cutoff); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(root, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestFSReverseScanLargeFileAndOffsets(t *testing.T) {
	ctx := context.Background()
	user := &database.User{ID: 1, Username: "alice", HistoryID: "u1"}
	network := &database.Network{ID: 1, Name: "net", HistoryID: "n1"}
	ms := NewFSStore(t.TempDir(), user)
	defer ms.Close()

	// Write > 100 KiB into today's day file so reverse scanning spans multiple 64 KiB chunks.
	day := truncateDay(time.Now()).AddDate(0, 0, -1)
	const total = 1500
	padding := strings.Repeat("x", 60)
	ids := make([]string, total)
	for i := 0; i < total; i++ {
		ts := day.Add(time.Duration(i) * time.Second)
		id, err := ms.Append(ctx, network, "#big", &irc.Message{
			Tags:    irc.Tags{"time": xirc.FormatServerTime(ts)},
			Prefix:  &irc.Prefix{Name: "bob", User: "b", Host: "h"},
			Command: "PRIVMSG",
			Params:  []string{"#big", fmt.Sprintf("line-%04d %s", i, padding)},
		})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = id
	}

	// Load last 10 lines before the end of the day.
	got, err := ms.LoadBeforeTime(ctx, day.Add(24*time.Hour), day.Add(-time.Second), &LoadMessageOptions{
		Network: network,
		Entity:  "#big",
		Limit:   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10 {
		t.Fatalf("LoadBeforeTime len = %d, want 10", len(got))
	}
	for i, msg := range got {
		wantIdx := total - 10 + i
		if msg.Tags["msgid"] != ids[wantIdx] {
			t.Fatalf("idx %d msgid = %q, want %q", i, msg.Tags["msgid"], ids[wantIdx])
		}
		found, err := ms.FindMsgID(ctx, network, "#big", msg.Tags["msgid"])
		if err != nil || found.Params[1] != msg.Params[1] {
			t.Fatalf("FindMsgID(%d) = %v, %v", i, found, err)
		}
	}

	// LoadLatestID using an ID near the end exercises afterOffset + reverse scan.
	after, err := ms.LoadLatestID(ctx, ids[total-5], &LoadMessageOptions{
		Network: network,
		Entity:  "#big",
		Limit:   10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != 4 {
		t.Fatalf("LoadLatestID len = %d, want 4", len(after))
	}
	if after[0].Tags["msgid"] != ids[total-4] || after[3].Tags["msgid"] != ids[total-1] {
		t.Fatalf("LoadLatestID boundaries mismatch: first=%q last=%q", after[0].Tags["msgid"], after[3].Tags["msgid"])
	}
}

func TestFSSearchFilterSafetyAndEarlyStop(t *testing.T) {
	// makeMessageFilter must not panic on messages without Params[1] or nil Prefix.
	filter := makeMessageFilter("bob", "hello", false)
	if filter(&irc.Message{Command: "JOIN", Params: []string{"#c"}}) {
		t.Fatal("expected JOIN without Prefix/Params[1] not to match")
	}
	if filter(&irc.Message{Prefix: &irc.Prefix{Name: "bob"}, Command: "JOIN", Params: []string{"#c"}}) {
		t.Fatal("expected 1-param message not to match text filter")
	}
	if !filter(&irc.Message{Prefix: &irc.Prefix{Name: "bob"}, Command: "PRIVMSG", Params: []string{"#c", "Hello world"}}) {
		t.Fatal("expected matching PRIVMSG to pass filter")
	}

	ctx := context.Background()
	user := &database.User{ID: 1, Username: "alice", HistoryID: "u1"}
	network := &database.Network{ID: 1, Name: "net", HistoryID: "n1"}
	ms := NewFSStore(t.TempDir(), user)
	defer ms.Close()

	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	if _, err := ms.Append(ctx, network, "#s", &irc.Message{
		Tags:    irc.Tags{"time": xirc.FormatServerTime(day)},
		Prefix:  &irc.Prefix{Name: "bob"},
		Command: "PRIVMSG",
		Params:  []string{"#s", "findme needle"},
	}); err != nil {
		t.Fatal(err)
	}

	// Search with Start bound after all logs stops immediately and returns empty.
	res, err := ms.Search(ctx, network, &SearchMessageOptions{
		In:    "#s",
		Start: day.Add(48 * time.Hour),
		Limit: 10,
		Text:  "needle",
	})
	if err != nil || len(res) != 0 {
		t.Fatalf("Search after newest log = %v, %v; want empty", res, err)
	}

	// Search with End bound before all logs stops immediately and returns empty.
	res, err = ms.Search(ctx, network, &SearchMessageOptions{
		In:    "#s",
		End:   day.Add(-48 * time.Hour),
		Limit: 10,
		Text:  "needle",
	})
	if err != nil || len(res) != 0 {
		t.Fatalf("Search before oldest log = %v, %v; want empty", res, err)
	}

	// Search in range finds the message.
	res, err = ms.Search(ctx, network, &SearchMessageOptions{
		In:    "#s",
		Start: day.Add(-time.Hour),
		End:   day.Add(time.Hour),
		Limit: 10,
		From:  "bob",
		Text:  "NEEDLE",
	})
	if err != nil || len(res) != 1 || res[0].Params[1] != "findme needle" {
		t.Fatalf("Search in range = %v, %v; want 1 match", res, err)
	}
}

func TestFSListTargetsNarrowAndWideRange(t *testing.T) {
	ctx := context.Background()
	user := &database.User{ID: 1, Username: "alice", HistoryID: "u1"}
	network := &database.Network{ID: 1, Name: "net", HistoryID: "n1"}
	ms := NewFSStore(t.TempDir(), user)
	defer ms.Close()

	now := time.Now().Truncate(time.Second)
	oldDay := now.AddDate(0, 0, -45)
	recentDay := now.Add(-2 * time.Hour)

	writeLog := func(entity string, day time.Time, modTime time.Time) {
		t.Helper()
		p := ms.logPath(network, entity, day)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("[12:00:00] <bob> hi\n"), 0o640); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, modTime, modTime); err != nil {
			t.Fatal(err)
		}
	}

	writeLog("#old", oldDay, oldDay)
	writeLog("#recent", oldDay, oldDay)
	writeLog("#recent", recentDay, recentDay)

	// Narrow range near present (uses date-range stat path).
	narrow, err := ms.ListTargets(ctx, network, now.Add(-24*time.Hour), now.Add(time.Minute), 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(narrow) != 1 || narrow[0].Name != "#recent" {
		t.Fatalf("narrow ListTargets = %+v, want [#recent]", narrow)
	}

	// Unbounded range (uses ReadDir + single newest file stat path).
	wide, err := ms.ListTargets(ctx, network, now.Add(time.Minute), time.Time{}, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(wide) != 2 || wide[0].Name != "#recent" || wide[1].Name != "#old" {
		t.Fatalf("wide ListTargets = %+v, want [#recent, #old]", wide)
	}
}
