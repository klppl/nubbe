package msgstore

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFSHistoryUsageMatchesRetention(t *testing.T) {
	root := t.TempDir()
	write := func(dir, file, content string) {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("alice/net/channel", "2026-01-01.log", "one\ntwo\n")
	write("alice/net/channel", "2026-01-02.log", "three\n")
	write("bob/net/channel", "2026-01-01.log", "other\n")
	write("alice/net/channel", "2026-00-01.log", "invalid date\n")
	cutoff := time.Date(2026, 1, 2, 23, 0, 0, 0, time.Local)
	usage, err := FSHistoryUsage(t.Context(), root, "alice", cutoff)
	if err != nil || len(usage) != 1 || usage[0].Messages != 3 || usage[0].ExpiredMessages != 2 || usage[0].ExpiredBytes != 8 {
		t.Fatalf("preview = %+v, error %v", usage, err)
	}
	if err := DeleteMessagesBefore(root, cutoff); err != nil {
		t.Fatal(err)
	}
	remaining, err := FSHistoryUsage(t.Context(), root, "alice", cutoff)
	if err != nil || len(remaining) != 1 || remaining[0].Messages != 1 || remaining[0].Bytes != 6 || remaining[0].ExpiredMessages != 0 {
		t.Fatalf("after actual expiry = %+v, error %v", remaining, err)
	}
}
