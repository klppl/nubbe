package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klppl/nubbe/logging"
	"github.com/klppl/nubbe/msgstore"
)

func loadString(t *testing.T, s string) (*Server, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config")
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func TestLogDirectives(t *testing.T) {
	srv, err := loadString(t, "log-level debug\nlog-format json\nlog-file /var/log/nubbe.log 10 2\nlog fs /var/lib/nubbe/logs\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Log{Level: slog.LevelDebug, Format: logging.FormatJSON, File: "/var/log/nubbe.log", MaxSizeMiB: 10, MaxBackups: 2}
	if srv.Log != want {
		t.Errorf("Log = %+v, want %+v", srv.Log, want)
	}
	// "log" remains an alias for message-store
	if srv.MsgStore.Driver != msgstore.DriverFS || srv.MsgStore.Source != "/var/lib/nubbe/logs" {
		t.Errorf("MsgStore = %+v", srv.MsgStore)
	}

	srv, err = loadString(t, "log-file /tmp/n.log\n")
	if err != nil {
		t.Fatal(err)
	}
	if srv.Log.MaxSizeMiB != logging.DefaultMaxSizeMiB || srv.Log.MaxBackups != logging.DefaultMaxBackups || srv.Log.Level != slog.LevelInfo {
		t.Errorf("defaults not applied: %+v", srv.Log)
	}
}

func TestLogDirectivesInvalid(t *testing.T) {
	for _, tc := range []struct{ cfg, err string }{
		{"log-level loud", "directive log-level"},
		{"log-format xml", "directive log-format"},
		{"log-file", "directive log-file"},
		{"log-file /x 0", "max size"},
		{"log-file /x 1 -1", "max backups"},
		{"log-file /x 1 2 3", "1 to 3 parameters"},
	} {
		_, err := loadString(t, tc.cfg+"\n")
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: got error %v, want %q", tc.cfg, err, tc.err)
		}
	}
}
