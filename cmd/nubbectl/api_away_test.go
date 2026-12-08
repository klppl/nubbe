package main

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPIAwayFlags(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	sock := startTestAPIServer(t, svc)

	out, _, err := runCLI(t, sock, "secret123\n",
		"user", "create", "alice", "-password-stdin",
		"-away-message", "Gone for tea",
		"-away-delay", "2m",
		"-away-nick", "%nick%_away",
		"-o", "json",
	)
	if err != nil {
		t.Fatalf("user create: %v", err)
	}
	var u httpapi.User
	if err := json.Unmarshal([]byte(out), &u); err != nil {
		t.Fatalf("unmarshal user: %v\n%s", err, out)
	}
	if u.AwayMessage != "Gone for tea" || u.AwayDelay != 120 || u.AwayNick != "%nick%_away" {
		t.Fatalf("created user away = (%q, %d, %q)", u.AwayMessage, u.AwayDelay, u.AwayNick)
	}

	out, _, err = runCLI(t, sock, "", "user", "show", "alice")
	if err != nil || !strings.Contains(out, "Gone for tea") || !strings.Contains(out, "120s") || !strings.Contains(out, "%nick%_away") {
		t.Fatalf("user show text = %q, err = %v", out, err)
	}

	out, _, err = runCLI(t, sock, "",
		"network", "create", "alice", "-addr", "ircs://irc.libera.chat", "-name", "libera",
		"-away-message", "AFK", "-away-delay", "30s", "-away-nick", "alice_afk", "-o", "json",
	)
	if err != nil {
		t.Fatalf("network create: %v", err)
	}
	var net httpapi.Network
	if err := json.Unmarshal([]byte(out), &net); err != nil {
		t.Fatalf("unmarshal network: %v\n%s", err, out)
	}
	if net.AwayMessage != "AFK" || net.AwayDelay != 30 || net.AwayNick != "alice_afk" {
		t.Fatalf("created network away = (%q, %d, %q)", net.AwayMessage, net.AwayDelay, net.AwayNick)
	}

	out, _, err = runCLI(t, sock, "", "network", "show", "alice", "1")
	if err != nil || !strings.Contains(out, "AwayMessage:") || !strings.Contains(out, "30s") || !strings.Contains(out, "alice_afk") {
		t.Fatalf("network show text = %q, err = %v", out, err)
	}

	if _, _, err := runCLI(t, sock, "", "network", "update", "alice", "1", "-away-delay", "inherit"); err != nil {
		t.Fatalf("network update inherit: %v", err)
	}
	out, _, err = runCLI(t, sock, "", "network", "show", "alice", "1", "-o", "json")
	if err != nil {
		t.Fatalf("network show json: %v", err)
	}
	var ns httpapi.NetworkStatus
	if err := json.Unmarshal([]byte(out), &ns); err != nil {
		t.Fatalf("unmarshal network status: %v", err)
	}
	if ns.AwayDelay != -1 {
		t.Fatalf("network AwayDelay = %d, want -1", ns.AwayDelay)
	}
}
