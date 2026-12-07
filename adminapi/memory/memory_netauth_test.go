package memory

import (
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
)

func TestNetworkAuthAndDevices(t *testing.T) {
	s := New(Options{BcryptCost: bcrypt.MinCost})
	ctx := context.Background()
	if _, err := s.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-password")}); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org")})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetNetworkSASLPlain(ctx, "alice", n.ID, "acct", "test-sasl-password"); err != nil {
		t.Fatal(err)
	}
	status, err := s.GetNetworkSASL(ctx, "alice", n.ID)
	if err != nil || *status != (adminapi.SASLStatus{Mechanism: "PLAIN", PlainUsername: "acct"}) {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if _, err := s.GenerateNetworkCert(ctx, "alice", n.ID, "invalid", 0); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("invalid key type: %v", err)
	}
	generated, err := s.GenerateNetworkCert(ctx, "alice", n.ID, "ecdsa", 0)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := s.NetworkCertFingerprints(ctx, "alice", n.ID)
	if err != nil || *fp != *generated {
		t.Fatalf("fingerprints = %+v, %v", fp, err)
	}
	if err := s.ResetNetworkSASL(ctx, "alice", n.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.NetworkCertFingerprints(ctx, "alice", n.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("fingerprints after reset: %v", err)
	}
	if err := s.SetNetworkState("alice", n.ID, adminapi.Connected, "old error", 4, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.ReconnectNetwork(ctx, "alice", n.ID); err != nil {
		t.Fatal(err)
	}
	if net, err := s.GetNetwork(ctx, "alice", n.ID); err != nil || net.State != adminapi.Disconnected || net.Channels != 0 || net.LastError != "" {
		t.Fatalf("network after reconnect = %+v, %v", net, err)
	}
	if err := s.SetDeviceCertificates("alice", []adminapi.DeviceCertificate{{ID: 1, Label: "laptop"}}); err != nil {
		t.Fatal(err)
	}
	certs, err := s.ListDeviceCertificates(ctx, "alice")
	if err != nil || len(certs) != 1 || certs[0].ID != 1 {
		t.Fatalf("certificates = %+v, %v", certs, err)
	}
	certs[0].ID = 5
	if err := s.DeleteDeviceCertificate(ctx, "alice", 1); err != nil {
		t.Fatal(err)
	}
	if certs, err := s.ListDeviceCertificates(ctx, "alice"); err != nil || len(certs) != 0 {
		t.Fatalf("certificates after delete = %+v, %v", certs, err)
	}
}
