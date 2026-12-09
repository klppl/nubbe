package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPIHistoryCommands(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	pw := "pw"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &pw}); err != nil {
		t.Fatal(err)
	}
	addr := "ircs://irc.example.org"
	n, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for i := range 1500 {
		svc.AddHistory("alice", n.ID, adminapi.HistoryMessage{
			Time: start.Add(time.Duration(i) * time.Second), Command: "PRIVMSG", From: "bob", Target: "#go", Text: fmt.Sprintf("line %d", i),
		})
	}
	svc.AddHistory("alice", n.ID, adminapi.HistoryMessage{Time: start.Add(time.Hour), Command: "PRIVMSG", From: "carol", Target: "carol", Text: "find me"})
	id := strconv.FormatInt(n.ID, 10)
	sock := startTestAPIServer(t, svc)

	out, _, err := runCLI(t, sock, "", "history", "targets", "alice", id)
	if err != nil || !strings.HasPrefix(out, "carol\t") || !strings.Contains(out, "#go\t") {
		t.Fatalf("history targets: %q, %v", out, err)
	}
	out, stderr, err := runCLI(t, sock, "", "history", "show", "alice", id, "#go", "-limit", "2")
	if err != nil || out != "[2026-12-01 10:24:58] <bob> line 1498\n[2026-12-01 10:24:59] <bob> line 1499\n" {
		t.Fatalf("history show: %q, %v", out, err)
	}
	cursor, ok := strings.CutPrefix(strings.TrimSpace(stderr), "older messages: -cursor ")
	if !ok {
		t.Fatalf("history show: no cursor hint in %q", stderr)
	}
	out, _, err = runCLI(t, sock, "", "history", "show", "alice", id, "#go", "-limit", "2", "-cursor", cursor)
	if err != nil || out != "[2026-12-01 10:24:56] <bob> line 1496\n[2026-12-01 10:24:57] <bob> line 1497\n" {
		t.Fatalf("history show -cursor: %q, %v", out, err)
	}
	out, _, err = runCLI(t, sock, "", "history", "search", "alice", id, "find", "me", "-o", "json")
	var msgs []adminapi.HistoryMessage
	if err != nil || json.Unmarshal([]byte(out), &msgs) != nil || len(msgs) != 1 || msgs[0].Target != "carol" {
		t.Fatalf("history search: %q, %v", out, err)
	}
	// Export pages through more than one query.
	out, _, err = runCLI(t, sock, "", "history", "export", "alice", id, "#go")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); err != nil || len(lines) != 1500 || !strings.HasSuffix(lines[0], "line 0") || !strings.HasSuffix(lines[1499], "line 1499") {
		t.Fatalf("history export: %d lines, %v", len(lines), err)
	}
	if _, _, err := runCLI(t, sock, "", "history", "export", "alice", id, "#go", "-format", "xml"); err == nil {
		t.Errorf("export accepted an unknown format")
	}
}
