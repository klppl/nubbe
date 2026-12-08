package main

import (
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestAPIBuffextrasFlags(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	sock := startTestAPIServer(t, svc)

	out, _, err := runCLI(t, sock, "secret123\n",
		"user", "create", "alice", "-password-stdin", "-buffextras", "true", "-o", "json",
	)
	if err != nil {
		t.Fatalf("user create: %v", err)
	}
	var u httpapi.User
	if err := json.Unmarshal([]byte(out), &u); err != nil || !u.Buffextras {
		t.Fatalf("created user Buffextras = %v (err=%v)", u.Buffextras, err)
	}

	out, _, err = runCLI(t, sock, "", "user", "show", "alice")
	if err != nil || !strings.Contains(out, "Buffextras:") {
		t.Fatalf("user show text = %q, err = %v", out, err)
	}

	out, _, err = runCLI(t, sock, "",
		"network", "create", "alice", "-addr", "ircs://irc.libera.chat", "-buffextras", "false", "-o", "json",
	)
	if err != nil {
		t.Fatalf("network create: %v", err)
	}
	var net httpapi.Network
	if err := json.Unmarshal([]byte(out), &net); err != nil || net.Buffextras == nil || *net.Buffextras {
		t.Fatalf("network Buffextras = %v (err=%v)", net.Buffextras, err)
	}

	if _, _, err := runCLI(t, sock, "", "network", "update", "alice", "1", "-buffextras", "inherit"); err != nil {
		t.Fatalf("network update inherit: %v", err)
	}
	out, _, err = runCLI(t, sock, "", "network", "show", "alice", "1", "-o", "json")
	if err != nil {
		t.Fatalf("network show json: %v", err)
	}
	var ns httpapi.NetworkStatus
	if err := json.Unmarshal([]byte(out), &ns); err != nil || ns.Buffextras != nil {
		t.Fatalf("after inherit Buffextras = %v (err=%v)", ns.Buffextras, err)
	}
}
