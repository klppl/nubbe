package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/logging"
	"github.com/klppl/nubbe/msgstore"
	"github.com/klppl/nubbe/plugin"
)

func TestFileUploadLimits(t *testing.T) {
	srv, err := loadString(t, "file-upload fs ./uploads\nfile-upload-user-quota 1024\nfile-upload-global-quota 4096\nfile-upload-expiry 1d\n")
	if err != nil {
		t.Fatal(err)
	}
	if limits := srv.FileUpload.Limits; limits.UserBytes != 1024 || limits.GlobalBytes != 4096 || limits.Expiry != 24*time.Hour {
		t.Fatalf("unexpected limits: %+v", limits)
	}
	for _, invalid := range []string{
		"file-upload fs ./uploads\nfile-upload-global-quota -1\n",
		"file-upload fs ./uploads\nfile-upload-expiry -1d\n",
		"file-upload http https://uploads.example\nfile-upload-user-quota 42\n",
	} {
		if _, err := loadString(t, invalid); err == nil {
			t.Errorf("accepted invalid upload configuration %q", invalid)
		}
	}
}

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

func TestUpstreamInsecureDirective(t *testing.T) {
	srv, err := loadString(t, "")
	if err != nil {
		t.Fatal(err)
	}
	if srv.UpstreamInsecure != UpstreamInsecureAllow {
		t.Errorf("default UpstreamInsecure = %q, want allow", srv.UpstreamInsecure)
	}

	for _, p := range []UpstreamInsecurePolicy{UpstreamInsecureAllow, UpstreamInsecureAdminOnly, UpstreamInsecureDeny} {
		srv, err := loadString(t, "upstream-insecure "+string(p)+"\n")
		if err != nil {
			t.Fatalf("%q: %v", p, err)
		}
		if srv.UpstreamInsecure != p {
			t.Errorf("UpstreamInsecure = %q, want %q", srv.UpstreamInsecure, p)
		}
	}

	if _, err := loadString(t, "upstream-insecure maybe\n"); err == nil || !strings.Contains(err.Error(), "directive upstream-insecure") {
		t.Errorf("invalid policy: got error %v", err)
	}
}

func TestUpstreamInsecurePolicyAllows(t *testing.T) {
	for _, tc := range []struct {
		policy          UpstreamInsecurePolicy
		admin, nonAdmin bool
	}{
		{"", true, true},
		{UpstreamInsecureAllow, true, true},
		{UpstreamInsecureAdminOnly, true, false},
		{UpstreamInsecureDeny, false, false},
	} {
		if got := tc.policy.Allows(true); got != tc.admin {
			t.Errorf("%q.Allows(admin) = %v, want %v", tc.policy, got, tc.admin)
		}
		if got := tc.policy.Allows(false); got != tc.nonAdmin {
			t.Errorf("%q.Allows(non-admin) = %v, want %v", tc.policy, got, tc.nonAdmin)
		}
	}
}

func TestPluginDirectives(t *testing.T) {
	srv, err := loadString(t, `
hostname irc.example.org

plugin highlight {
	keyword alert
	keyword "production down"
	extra a b
	flag
}

plugin bare

plugin empty {
}
`)
	if err != nil {
		t.Fatal(err)
	}
	if srv.Hostname != "irc.example.org" {
		t.Errorf("Hostname = %q, want irc.example.org", srv.Hostname)
	}

	want := []plugin.PluginConfig{
		{
			Name: "highlight",
			Config: map[string][]string{
				"keyword": {"alert", "production down"},
				"extra":   {"a", "b"},
				"flag":    {},
			},
		},
		{
			Name: "bare",
		},
		{
			Name: "empty",
		},
	}
	if !reflect.DeepEqual(srv.Plugins, want) {
		t.Errorf("Plugins = %#v, want %#v", srv.Plugins, want)
	}
}

func TestPluginDirectivesInvalid(t *testing.T) {
	for _, tc := range []struct{ cfg, err string }{
		{"plugin\n", "requires exactly one parameter"},
		{"plugin a b\n", "requires exactly one parameter"},
		{"plugin \"\"\n", "must not be empty"},
		{"plugin \"  \"\n", "must not be empty"},
		{"plugin dup\nplugin dup\n", "duplicate plugin"},
		{"plugin foo {\n\tbar {\n\t\tbaz 1\n\t}\n}\n", "does not accept nested blocks"},
	} {
		_, err := loadString(t, tc.cfg)
		if err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%q: got error %v, want %q", tc.cfg, err, tc.err)
		}
	}
}

func TestConnLimitDirectives(t *testing.T) {
	srv, err := loadString(t, "hostname x\n")
	if err != nil {
		t.Fatal(err)
	}
	if srv.MaxUnauthConnsPerIP != DefaultMaxUnauthConnsPerIP || srv.MaxConnRatePerIP != DefaultMaxConnRatePerIP {
		t.Errorf("defaults = %v, %v", srv.MaxUnauthConnsPerIP, srv.MaxConnRatePerIP)
	}

	srv, err = loadString(t, "max-unauth-conns-per-ip 3\nmax-conn-rate-per-ip 0\n")
	if err != nil {
		t.Fatal(err)
	}
	if srv.MaxUnauthConnsPerIP != 3 || srv.MaxConnRatePerIP != 0 {
		t.Errorf("got %v, %v, want 3, 0", srv.MaxUnauthConnsPerIP, srv.MaxConnRatePerIP)
	}

	for _, cfg := range []string{"max-unauth-conns-per-ip -1", "max-conn-rate-per-ip many"} {
		if _, err := loadString(t, cfg+"\n"); err == nil || !strings.Contains(err.Error(), strings.Fields(cfg)[0]) {
			t.Errorf("%q: got error %v", cfg, err)
		}
	}
}

func TestLogRotationRejectsOverflow(t *testing.T) {
	_, err := loadString(t, "log-file /tmp/n.log 8796093022208\n")
	if err == nil || !strings.Contains(err.Error(), "max size") {
		t.Fatalf("load error = %v, want invalid rotation size", err)
	}
}

func TestUpstreamFloodDirective(t *testing.T) {
	srv, err := loadString(t, "hostname x\n")
	if err != nil {
		t.Fatal(err)
	}
	if srv.UpstreamFloodDelay != DefaultUpstreamFloodDelay || srv.UpstreamFloodBurst != DefaultUpstreamFloodBurst {
		t.Errorf("defaults = %v, %v", srv.UpstreamFloodDelay, srv.UpstreamFloodBurst)
	}
	srv, err = loadString(t, "upstream-flood 500ms 4\n")
	if err != nil {
		t.Fatal(err)
	}
	if srv.UpstreamFloodDelay != 500*time.Millisecond || srv.UpstreamFloodBurst != 4 {
		t.Errorf("got %v, %v", srv.UpstreamFloodDelay, srv.UpstreamFloodBurst)
	}
	srv, err = loadString(t, "upstream-flood 0 1\n")
	if err != nil || srv.UpstreamFloodDelay != 0 {
		t.Errorf("disable: %v, %v", srv, err)
	}
	for _, cfg := range []string{"upstream-flood 2s", "upstream-flood fast 10", "upstream-flood -1s 10", "upstream-flood 2s 0", "upstream-flood 2s x"} {
		if _, err := loadString(t, cfg+"\n"); err == nil || !strings.Contains(err.Error(), "upstream-flood") {
			t.Errorf("%q: got %v", cfg, err)
		}
	}
}

func TestParseDriverSource(t *testing.T) {
	for _, tc := range []struct {
		spec       string
		wantDriver string
		wantSource string
	}{
		{"sqlite3:/var/lib/nubbe/main.db", "sqlite3", "/var/lib/nubbe/main.db"},
		{"postgres:postgres://user:pass@localhost/nubbe", "postgres", "postgres://user:pass@localhost/nubbe"},
	} {
		driver, source, err := ParseDriverSource(tc.spec)
		if err != nil || driver != tc.wantDriver || source != tc.wantSource {
			t.Errorf("ParseDriverSource(%q) = (%q, %q, %v), want (%q, %q, nil)", tc.spec, driver, source, err, tc.wantDriver, tc.wantSource)
		}
	}
	for _, bad := range []string{"", "sqlite3", ":source", "sqlite3:"} {
		if _, _, err := ParseDriverSource(bad); err == nil {
			t.Errorf("ParseDriverSource(%q) succeeded, want error", bad)
		}
	}
}
