package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestEndToEndNubbedAndNubbectl(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping end-to-end daemon test in -short mode")
	}

	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	nubbedBin := filepath.Join(dir, "nubbed")
	ctlBin := filepath.Join(dir, "nubbectl")

	build := func(out, pkg string) {
		t.Helper()
		cmd := exec.Command("go", "build", "-o", out, pkg)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", pkg, err, b)
		}
	}
	build(nubbedBin, "github.com/klppl/nubbe/cmd/nubbed")
	build(ctlBin, "github.com/klppl/nubbe/cmd/nubbectl")

	sockPath := filepath.Join(dir, "api")
	dbPath := filepath.Join(dir, "nubbe.db")
	cfgPath := filepath.Join(dir, "config")
	cfgContent := fmt.Sprintf("listen unix+adminapi://%s\ndb sqlite3 %s\nhostname e2e.example.test\n", sockPath, dbPath)
	if err := os.WriteFile(cfgPath, []byte(cfgContent), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var daemonLogs syncBuffer
	daemon := exec.Command(nubbedBin, "-config", cfgPath)
	daemon.Stdout = &daemonLogs
	daemon.Stderr = &daemonLogs
	if err := daemon.Start(); err != nil {
		t.Fatalf("start nubbed: %v", err)
	}
	t.Cleanup(func() {
		if daemon.Process != nil {
			_ = daemon.Process.Signal(syscall.SIGTERM)
			_ = daemon.Wait()
		}
	})

	// Wait for the unix+adminapi socket to appear.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Lstat(sockPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for socket %q\ndaemon output:\n%s", sockPath, daemonLogs.String())
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Verify socket file mode is 0600.
	info, err := os.Lstat(sockPath)
	if err != nil {
		t.Fatalf("Lstat socket: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %04o, want 0600", perm)
	}

	runCtl := func(stdin string, args ...string) string {
		t.Helper()
		fullArgs := append([]string{"-config", cfgPath}, args...)
		cmd := exec.Command(ctlBin, fullArgs...)
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("nubbectl %v failed: %v\noutput:\n%s\ndaemon:\n%s", args, err, out, daemonLogs.String())
		}
		return string(out)
	}

	// 1. Check status.
	statusJSON := runCtl("", "api", "status", "-o", "json")
	var st httpapi.ServerStatus
	if err := json.Unmarshal([]byte(statusJSON), &st); err != nil {
		t.Fatalf("unmarshal status: %v\n%s", err, statusJSON)
	}
	if st.Hostname != "e2e.example.test" {
		t.Fatalf("hostname = %q, want e2e.example.test", st.Hostname)
	}

	// 2. Create user via -password-stdin.
	runCtl("testpass123\n", "api", "user", "create", "alice", "-password-stdin", "-nick", "al", "-realname", "Alice Test")

	// 3. List users with -o json.
	usersJSON := runCtl("", "api", "users", "-o", "json")
	var users []httpapi.UserStatus
	if err := json.Unmarshal([]byte(usersJSON), &users); err != nil {
		t.Fatalf("unmarshal users: %v\n%s", err, usersJSON)
	}
	if len(users) != 1 || users[0].Username != "alice" || users[0].Nick != "al" {
		t.Fatalf("unexpected users: %+v", users)
	}

	// 4. Create network (disabled so no external IRC dial occurs).
	netJSON := runCtl("", "api", "network", "create", "alice",
		"-addr", "ircs://irc.example.invalid:6697",
		"-name", "example",
		"-nick", "al_net",
		"-connect-command", "MODE al_net +i",
		"-enabled", "false",
		"-o", "json",
	)
	var createdNet httpapi.Network
	if err := json.Unmarshal([]byte(netJSON), &createdNet); err != nil {
		t.Fatalf("unmarshal network: %v\n%s", err, netJSON)
	}
	if createdNet.ID == 0 || createdNet.Name != "example" {
		t.Fatalf("unexpected created network: %+v", createdNet)
	}

	// 5. List networks with -o json.
	netsJSON := runCtl("", "api", "networks", "alice", "-o", "json")
	var nets []httpapi.NetworkStatus
	if err := json.Unmarshal([]byte(netsJSON), &nets); err != nil {
		t.Fatalf("unmarshal networks: %v\n%s", err, netsJSON)
	}
	if len(nets) != 1 || nets[0].ID != createdNet.ID || nets[0].Name != "example" {
		t.Fatalf("unexpected networks: %+v", nets)
	}

	// 6. Check logs via -socket override (without -config).
	logsCmd := exec.Command(ctlBin, "-socket", sockPath, "api", "logs", "-n", "20", "-level", "info", "-o", "json")
	logsOut, err := logsCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("nubbectl -socket logs failed: %v\n%s", err, logsOut)
	}
	var logs []httpapi.LogRecord
	if err := json.Unmarshal(logsOut, &logs); err != nil {
		t.Fatalf("unmarshal logs: %v\n%s", err, logsOut)
	}
	if len(logs) == 0 {
		t.Fatalf("expected non-empty daemon logs")
	}

	// 7. Delete network and user.
	runCtl("", "api", "network", "delete", "alice", fmt.Sprintf("%d", createdNet.ID))
	runCtl("", "api", "user", "delete", "alice")

	// 8. Verify empty user list.
	usersJSON = runCtl("", "api", "users", "-o", "json")
	if err := json.Unmarshal([]byte(usersJSON), &users); err != nil {
		t.Fatalf("unmarshal users after delete: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("expected 0 users after delete, got %d", len(users))
	}

	// Load an admin-managed module, then exercise file precedence on SIGHUP.
	runCtl("", "api", "server", "plugin", "load", "highlight")
	runCtl("", "api", "server", "settings", "set", "title", "Administrative title")
	reloaded := cfgContent + "title \"Reloaded file title\"\nplugin highlight {\nkeyword \"reloaded keyword\"\n}\n"
	if err := os.WriteFile(cfgPath, []byte(reloaded), 0600); err != nil {
		t.Fatal(err)
	}
	if err := daemon.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	client := httpapi.NewClient(sockPath)
	defer client.CloseIdleConnections()
	deadline = time.Now().Add(5 * time.Second)
	for {
		catalog, err := client.ListServerPlugins(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if len(catalog) > 0 && catalog[0].Name == "highlight" && catalog[0].Source == adminapi.PluginSourceConfig {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("configuration did not reload: %+v\n%s", catalog, daemonLogs.String())
		}
		time.Sleep(25 * time.Millisecond)
	}
	if out := runCtl("", "api", "server", "info"); !strings.Contains(out, "Administrative title") {
		t.Fatalf("override lost after SIGHUP: %s", out)
	}
	runCtl("", "api", "server", "settings", "reset", "title")
	if out := runCtl("", "api", "server", "info"); !strings.Contains(out, "Reloaded file title") {
		t.Fatalf("reset did not recover file title: %s", out)
	}

	// 9. Graceful shutdown removes socket.
	if err := daemon.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM nubbed: %v", err)
	}
	if err := daemon.Wait(); err != nil {
		t.Fatalf("nubbed exit error: %v\nlogs:\n%s", err, daemonLogs.String())
	}
	daemon.Process = nil
	if _, err := os.Lstat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket %q to be removed on shutdown, err=%v", sockPath, err)
	}
}
