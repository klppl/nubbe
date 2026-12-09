package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/internal/certfp"
)

func TestAPICertRotationCommands(t *testing.T) {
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
	id := strconv.FormatInt(n.ID, 10)
	sock := startTestAPIServer(t, svc)

	key, cert, err := certfp.Generate("ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert})
	pem.Encode(&buf, &pem.Block{Type: "PRIVATE KEY", Bytes: key})
	fp := certfp.Fingerprints(cert)

	out, _, err := runCLI(t, sock, buf.String(), "cert", "import", "alice", id, "-pending")
	if err != nil || !strings.HasPrefix(out, "Pending:") || !strings.Contains(out, fp.SHA512) {
		t.Fatalf("cert import: %q, %v", out, err)
	}
	out, _, err = runCLI(t, sock, "", "cert", "status", "alice", id, "-o", "json")
	var certs adminapi.NetworkCerts
	if err != nil || json.Unmarshal([]byte(out), &certs) != nil || certs.Active != nil || certs.Pending == nil || certs.Pending.SHA512 != fp.SHA512 {
		t.Fatalf("cert status: %q, %v", out, err)
	}
	if !strings.Contains(out, `"sha512"`) {
		t.Errorf("JSON fingerprints are not lower case: %s", out)
	}
	out, _, err = runCLI(t, sock, "", "cert", "activate", "alice", id)
	if err != nil || !strings.Contains(out, "Active:\n  SHA-1") || !strings.Contains(out, "Pending: none") {
		t.Fatalf("cert activate: %q, %v", out, err)
	}
	if _, _, err := runCLI(t, sock, "", "cert", "stage", "alice", id, "-key-type", "ecdsa"); err != nil {
		t.Fatalf("cert stage: %v", err)
	}
	if out, _, err := runCLI(t, sock, "", "cert", "discard", "alice", id); err != nil || !strings.Contains(out, "deleted") {
		t.Fatalf("cert discard: %q, %v", out, err)
	}
	if _, _, err := runCLI(t, sock, "not pem", "cert", "import", "alice", id); err == nil {
		t.Fatalf("invalid PEM accepted")
	}
}
