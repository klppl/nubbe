package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestNetworkAuthCLI(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	password, addr := "test-login-password", "ircs://irc.example.org"
	if _, err := svc.CreateUser(ctx, "alice", adminapi.UserParams{Password: &password}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: &addr}); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetDeviceCertificates("alice", []adminapi.DeviceCertificate{{ID: 7, Label: "laptop"}}); err != nil {
		t.Fatal(err)
	}
	sock := startTestAPIServer(t, svc)
	run := func(stdin string, args ...string) string {
		t.Helper()
		out, _, err := runCLI(t, sock, stdin, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return out
	}
	run("test-sasl-password\n", "sasl", "set-plain", "alice", "1", "nickserv", "-password-stdin")
	var status httpapi.SASLStatus
	out := run("", "sasl", "status", "alice", "1", "-o", "json")
	if err := json.Unmarshal([]byte(out), &status); err != nil || status.Mechanism != "PLAIN" || status.PlainUsername != "nickserv" || strings.Contains(out, "password") {
		t.Fatalf("unexpected SASL status: %+v, %v", status, err)
	}
	run("test-sasl-password\n", "sasl", "set-scram", "alice", "1", "scramuser", "-sha512", "-password-stdin")
	out = run("", "sasl", "status", "alice", "1")
	if !strings.Contains(out, `SASL SCRAM-SHA-512 enabled with username "scramuser"`) {
		t.Fatalf("SCRAM status = %q", out)
	}
	run("", "cert", "generate", "alice", "1", "-key-type", "ed25519")
	if out := run("", "cert", "fingerprint", "alice", "1"); !strings.Contains(out, "SHA-512") {
		t.Fatal("missing certificate fingerprints")
	}
	run("", "sasl", "reset", "alice", "1")
	run("", "network", "reconnect", "alice", "1")
	if out := run("", "device-cert", "list", "alice"); !strings.Contains(out, "laptop") {
		t.Fatal("device certificate missing")
	}
	run("", "device-cert", "delete", "alice", "7", "-o", "json")
	if out := strings.TrimSpace(run("", "device-cert", "list", "alice", "-o", "json")); out != "[]" {
		t.Fatalf("devices after delete = %s", out)
	}
}
