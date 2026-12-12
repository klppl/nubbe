package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/config"
)

func startTestAPIServer(t *testing.T, svc adminapi.Service) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "api")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	ts := httptest.NewUnstartedServer(httpapi.NewHandler(svc, nil))
	ts.Listener = ln
	ts.Start()
	t.Cleanup(ts.Close)
	return sockPath
}

func runCLI(t *testing.T, sockPath, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opts := &apiOptions{
		output: "text",
		socket: sockPath,
		stdout: &stdout,
		stderr: &stderr,
		stdin:  strings.NewReader(stdin),
		isTTY:  func() bool { return false },
	}
	err := runAPI(context.Background(), opts, args)
	return stdout.String(), stderr.String(), err
}

func TestDiscoverAdminAPISocket(t *testing.T) {
	cfg := &config.Server{Listen: []string{"ircs://", "unix+admin:///run/nubbe/admin"}}
	if _, err := discoverAdminAPISocket(cfg); err == nil {
		t.Fatalf("expected error when unix+adminapi is missing")
	}

	cfg.Listen = append(cfg.Listen, "unix+adminapi://")
	got, err := discoverAdminAPISocket(cfg)
	if err != nil || got != config.DefaultUnixAdminAPIPath {
		t.Fatalf("default path: got (%q, %v), want (%q, nil)", got, err, config.DefaultUnixAdminAPIPath)
	}

	cfg.Listen = []string{"unix+adminapi:///tmp/custom.sock"}
	got, err = discoverAdminAPISocket(cfg)
	if err != nil || got != "/tmp/custom.sock" {
		t.Fatalf("custom path: got (%q, %v), want (/tmp/custom.sock, nil)", got, err)
	}
}

func TestAPICommandsEndToEnd(t *testing.T) {
	svc := memory.New(memory.Options{
		Hostname:   "irc.example.org",
		Version:    "0.9.0",
		StartedAt:  time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
		BcryptCost: bcrypt.MinCost,
	})
	svc.AppendLog(adminapi.LogRecord{
		Time:    time.Date(2026, 4, 1, 1, 0, 0, 0, time.UTC),
		Level:   slog.LevelDebug,
		Message: "debug event",
	})
	svc.AppendLog(adminapi.LogRecord{
		Time:    time.Date(2026, 4, 1, 1, 0, 1, 0, time.UTC),
		Level:   slog.LevelWarn,
		Message: "warn event",
		Attrs:   map[string]string{"user": "alice"},
	})

	sock := startTestAPIServer(t, svc)

	// status (text & json)
	out, _, err := runCLI(t, sock, "", "status")
	if err != nil {
		t.Fatalf("status text: %v", err)
	}
	if !strings.Contains(out, "irc.example.org") || !strings.Contains(out, "0.9.0") {
		t.Fatalf("unexpected status text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "status", "-o", "json")
	if err != nil {
		t.Fatalf("status json: %v", err)
	}
	var stDTO httpapi.ServerStatus
	if err := json.Unmarshal([]byte(out), &stDTO); err != nil {
		t.Fatalf("unmarshal status json: %v\n%s", err, out)
	}
	if stDTO.Hostname != "irc.example.org" {
		t.Fatalf("status json hostname = %q", stDTO.Hostname)
	}

	// user create without tty and without -password-stdin fails cleanly
	if _, _, err := runCLI(t, sock, "", "user", "create", "alice"); err == nil {
		t.Fatalf("expected error when creating user without tty or -password-stdin")
	}

	// user create with -password-stdin
	out, _, err = runCLI(t, sock, "hunter2\n", "user", "create", "alice", "-password-stdin", "-admin", "-nick", "al", "-realname", "Alice", "-max-networks", "3")
	if err != nil {
		t.Fatalf("user create: %v", err)
	}
	if !strings.Contains(out, "created user alice") {
		t.Fatalf("unexpected create output: %q", out)
	}

	// users (text & json)
	out, _, err = runCLI(t, sock, "", "users")
	if err != nil {
		t.Fatalf("users text: %v", err)
	}
	if !strings.Contains(out, "USERNAME") || !strings.Contains(out, "alice") {
		t.Fatalf("unexpected users text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "-o", "json", "users")
	if err != nil {
		t.Fatalf("users json: %v", err)
	}
	var userList []httpapi.UserStatus
	if err := json.Unmarshal([]byte(out), &userList); err != nil {
		t.Fatalf("unmarshal users json: %v", err)
	}
	if len(userList) != 1 || userList[0].Username != "alice" || !userList[0].Admin || userList[0].MaxNetworks != 3 {
		t.Fatalf("unexpected users json: %+v", userList)
	}

	// user update with space-separated "-enabled false" and "-nick"
	out, _, err = runCLI(t, sock, "", "user", "update", "alice", "-enabled", "false", "-nick", "al2")
	if err != nil {
		t.Fatalf("user update: %v", err)
	}
	if !strings.Contains(out, "updated user alice") {
		t.Fatalf("unexpected update output: %q", out)
	}

	// user show (json + text)
	out, _, err = runCLI(t, sock, "", "user", "show", "alice", "-o", "json")
	if err != nil {
		t.Fatalf("user show json: %v", err)
	}
	var gotUser httpapi.UserStatus
	if err := json.Unmarshal([]byte(out), &gotUser); err != nil {
		t.Fatalf("unmarshal user show: %v", err)
	}
	if gotUser.Enabled || gotUser.Nick != "al2" {
		t.Fatalf("user update not reflected: %+v", gotUser)
	}

	// re-enable user
	if _, _, err := runCLI(t, sock, "", "user", "update", "alice", "-enabled=true"); err != nil {
		t.Fatalf("re-enable user: %v", err)
	}

	// network create with repeatable -connect-command
	out, _, err = runCLI(t, sock, "", "network", "create", "alice",
		"-addr", "ircs://irc.libera.chat:6697",
		"-name", "libera",
		"-nick", "al_irc",
		"-username", "aluser",
		"-realname", "Alice IRC",
		"-pass", "supersecret",
		"-connect-command", "MODE al_irc +i",
		"-connect-command", "JOIN #go",
		"-certfp", "ABABABABABABABABABABABABABABABABABABABABABABABABABABABABABABABAB",
		"-auto-away", "true",
		"-enabled", "true",
		"-o", "json",
	)
	if err != nil {
		t.Fatalf("network create: %v", err)
	}
	var createdNet httpapi.Network
	if err := json.Unmarshal([]byte(out), &createdNet); err != nil {
		t.Fatalf("unmarshal network create: %v\n%s", err, out)
	}
	if createdNet.ID == 0 || createdNet.Name != "libera" || !createdNet.HasConnectCommands || !createdNet.HasPass {
		t.Fatalf("unexpected created network: %+v", createdNet)
	}

	// networks (text & json)
	out, _, err = runCLI(t, sock, "", "networks", "alice")
	if err != nil {
		t.Fatalf("networks text: %v", err)
	}
	if !strings.Contains(out, "libera") || !strings.Contains(out, "irc.libera.chat") {
		t.Fatalf("unexpected networks text:\n%s", out)
	}

	// network show reports credential presence without values.
	out, _, err = runCLI(t, sock, "", "network", "show", "alice", "1")
	if err != nil {
		t.Fatalf("network show text: %v", err)
	}
	if strings.Contains(out, "supersecret") || strings.Contains(out, "JOIN #go") {
		t.Fatalf("network show text leaked server password:\n%s", out)
	}
	if !strings.Contains(out, "Pass:") || !strings.Contains(out, "ConnectCommands:") || strings.Count(out, "(set)") != 2 {
		t.Fatalf("expected both credential presence indicators in network show text:\n%s", out)
	}

	// network update clearing connect commands & disabling
	if _, _, err := runCLI(t, sock, "", "network", "update", "alice", "1", "-connect-command", "", "-enabled", "false"); err != nil {
		t.Fatalf("network update: %v", err)
	}
	out, _, err = runCLI(t, sock, "", "network", "show", "alice", "1", "-o", "json")
	if err != nil {
		t.Fatalf("network show json: %v", err)
	}
	var gotNet httpapi.NetworkStatus
	if err := json.Unmarshal([]byte(out), &gotNet); err != nil {
		t.Fatalf("unmarshal network show: %v", err)
	}
	if gotNet.Enabled || gotNet.HasConnectCommands {
		t.Fatalf("network update not applied: %+v", gotNet)
	}

	// network delete
	if _, _, err := runCLI(t, sock, "", "network", "delete", "alice", "1"); err != nil {
		t.Fatalf("network delete: %v", err)
	}
	if _, _, err := runCLI(t, sock, "", "network", "show", "alice", "1"); err == nil {
		t.Fatalf("expected error showing deleted network")
	}

	// logs (text & json)
	out, _, err = runCLI(t, sock, "", "logs", "-n", "10", "-level", "warn")
	if err != nil {
		t.Fatalf("logs text: %v", err)
	}
	if !strings.Contains(out, "warn event") || strings.Contains(out, "debug event") || !strings.Contains(out, "user=alice") {
		t.Fatalf("unexpected logs text:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "logs", "-n", "10", "-level", "debug", "-o", "json")
	if err != nil {
		t.Fatalf("logs json: %v", err)
	}
	var logList []httpapi.LogRecord
	if err := json.Unmarshal([]byte(out), &logList); err != nil {
		t.Fatalf("unmarshal logs json: %v", err)
	}
	if len(logList) != 2 {
		t.Fatalf("expected 2 debug+ logs, got %d", len(logList))
	}

	// user delete
	if _, _, err := runCLI(t, sock, "", "user", "delete", "alice"); err != nil {
		t.Fatalf("user delete: %v", err)
	}
	if _, _, err := runCLI(t, sock, "", "user", "show", "alice"); err == nil {
		t.Fatalf("expected error showing deleted user")
	}
}

func TestInteractivePasswordPrompt(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	sock := startTestAPIServer(t, svc)

	// Matching prompts succeed
	var stdout, stderr bytes.Buffer
	prompts := [][]byte{[]byte("topsecret"), []byte("topsecret")}
	idx := 0
	opts := &apiOptions{
		output: "text",
		socket: sock,
		stdout: &stdout,
		stderr: &stderr,
		stdin:  strings.NewReader(""),
		isTTY:  func() bool { return true },
		readPassword: func() ([]byte, error) {
			p := prompts[idx]
			idx++
			return p, nil
		},
	}
	if err := runAPI(context.Background(), opts, []string{"user", "create", "bob"}); err != nil {
		t.Fatalf("interactive user create failed: %v", err)
	}
	if !strings.Contains(stderr.String(), "Password:") || !strings.Contains(stderr.String(), "Confirm password:") {
		t.Fatalf("expected password prompts on stderr, got: %q", stderr.String())
	}

	// Mismatched prompts fail
	stdout.Reset()
	stderr.Reset()
	prompts = [][]byte{[]byte("one"), []byte("two")}
	idx = 0
	if err := runAPI(context.Background(), opts, []string{"user", "create", "carol"}); err == nil || !strings.Contains(err.Error(), "do not match") {
		t.Fatalf("expected mismatch error, got: %v", err)
	}
}

func TestParsePositiveID(t *testing.T) {
	if got, err := parsePositiveID("42"); err != nil || got != 42 {
		t.Fatalf("parsePositiveID(42) = (%d, %v), want (42, nil)", got, err)
	}
	for _, raw := range []string{"0", "-1", "-42", "abc", "", "12x"} {
		if _, err := parsePositiveID(raw); err == nil || !strings.Contains(err.Error(), "invalid id") {
			t.Fatalf("parsePositiveID(%q) err = %v, want invalid id error", raw, err)
		}
	}
}

func TestSubCmdHelpers(t *testing.T) {
	var stderr bytes.Buffer
	opts := &apiOptions{stderr: &stderr}

	var count int
	pos, err := opts.parseSubCmd("test", "usage: test <arg>", []string{"hello", "-n", "3", "-o", "json"}, 1, 1, func(fs *flag.FlagSet) {
		fs.IntVar(&count, "n", 0, "count")
	})
	if err != nil {
		t.Fatalf("parseSubCmd valid: %v", err)
	}
	if len(pos) != 1 || pos[0] != "hello" || count != 3 || opts.output != "json" {
		t.Fatalf("parseSubCmd got pos=%v count=%d output=%q", pos, count, opts.output)
	}

	if _, err := opts.parseSubCmd("test", "usage: test <arg>", nil, 1, 1, nil); err == nil || err.Error() != "usage: test <arg>" {
		t.Fatalf("parseSubCmd missing arg err = %v", err)
	}
	if _, err := opts.parseSubCmd("test", "usage: test <arg>", []string{"a", "b"}, 1, 1, nil); err == nil || err.Error() != "usage: test <arg>" {
		t.Fatalf("parseSubCmd extra arg err = %v", err)
	}
	opts.output = "yaml"
	if _, err := opts.parseSubCmd("test", "usage: test", nil, 0, 0, nil); err == nil || !strings.Contains(err.Error(), "invalid output format") {
		t.Fatalf("parseSubCmd invalid output err = %v", err)
	}

	// runSubCmd invokes fn with the injected client and validates args before connecting.
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	opts = &apiOptions{output: "text", stderr: &stderr, client: svc}
	called := false
	err = opts.runSubCmd("test", "usage: test <x>", []string{"ok"}, 1, 1, nil, func(c adminapi.Service, gotPos []string) error {
		called = true
		if c != svc || len(gotPos) != 1 || gotPos[0] != "ok" {
			t.Fatalf("unexpected callback args: c=%v pos=%v", c, gotPos)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatalf("runSubCmd err=%v called=%v", err, called)
	}

	// Rejecting non-positive IDs consistently across commands.
	for _, cmd := range [][]string{
		{"network", "show", "alice", "0"},
		{"network", "update", "-name", "x", "--", "alice", "-1"},
		{"network", "delete", "alice", "abc"},
		{"network", "perform", "list", "alice", "0"},
		{"channel", "list", "alice", "0"},
		{"history", "targets", "--", "alice", "-2"},
	} {
		_, _, err := runCLI(t, "/nonexistent", "", cmd...)
		if err == nil || !strings.Contains(err.Error(), "invalid id") {
			t.Fatalf("cmd %v err = %v, want invalid id", cmd, err)
		}
	}
}
