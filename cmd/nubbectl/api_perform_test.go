package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPINetworkPerformCommands(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	sock := startTestAPIServer(t, svc)

	if _, _, err := runCLI(t, sock, "secret123\n", "user", "create", "alice", "-password-stdin"); err != nil {
		t.Fatalf("user create: %v", err)
	}
	if _, _, err := runCLI(t, sock, "", "network", "create", "alice", "-addr", "ircs://irc.libera.chat", "-name", "libera"); err != nil {
		t.Fatalf("network create: %v", err)
	}

	// Empty list.
	out, _, err := runCLI(t, sock, "", "network", "perform", "list", "alice", "1")
	if err != nil || !strings.Contains(out, "No perform commands") {
		t.Fatalf("list empty: out=%q err=%v", out, err)
	}

	// Add two commands, one with a password.
	out, _, err = runCLI(t, sock, "", "network", "perform", "add", "alice", "1", "PRIVMSG AuthServ :AUTH alice supersecret")
	if err != nil {
		t.Fatalf("add 1: %v", err)
	}
	if strings.Contains(out, "supersecret") || !strings.Contains(out, "AUTH <redacted>") {
		t.Fatalf("unexpected add 1 output:\n%s", out)
	}

	out, _, err = runCLI(t, sock, "", "network", "perform", "add", "alice", "1", "MODE %nick% +i")
	if err != nil {
		t.Fatalf("add 2: %v", err)
	}
	if !strings.Contains(out, "2. MODE %nick% +i") {
		t.Fatalf("unexpected add 2 output:\n%s", out)
	}

	// Move 2 to 1 and check JSON list.
	if _, _, err := runCLI(t, sock, "", "network", "perform", "move", "alice", "1", "2", "1"); err != nil {
		t.Fatalf("move: %v", err)
	}
	out, _, err = runCLI(t, sock, "", "network", "perform", "list", "alice", "1", "-o", "json")
	if err != nil {
		t.Fatalf("list json: %v", err)
	}
	var list []string
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, out)
	}
	want := []string{"MODE %nick% +i", "PRIVMSG AuthServ :AUTH <redacted>"}
	if !slices.Equal(list, want) {
		t.Fatalf("list = %q, want %q", list, want)
	}

	// Remove 1.
	out, _, err = runCLI(t, sock, "", "network", "perform", "remove", "alice", "1", "1")
	if err != nil || strings.Contains(out, "MODE %nick% +i") || !strings.Contains(out, "1. PRIVMSG AuthServ :AUTH <redacted>") {
		t.Fatalf("remove: out=%q err=%v", out, err)
	}

	// Clear.
	out, _, err = runCLI(t, sock, "", "network", "perform", "clear", "alice", "1")
	if err != nil || !strings.Contains(out, "No perform commands") {
		t.Fatalf("clear: out=%q err=%v", out, err)
	}
}
