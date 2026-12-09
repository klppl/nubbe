package httpapi_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
)

func TestNetworkAuthRoundTrip(t *testing.T) {
	svc := memory.New(memory.Options{BcryptCost: bcrypt.MinCost})
	_, client := startUnixServer(t, svc, nil)
	ctx := context.Background()
	if _, err := client.CreateUser(ctx, "alice", adminapi.UserParams{Password: strPtr("test-login-password")}); err != nil {
		t.Fatal(err)
	}
	net, err := client.CreateNetwork(ctx, "alice", adminapi.NetworkParams{Addr: strPtr("ircs://irc.example.org"), Enabled: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetNetworkSASLPlain(ctx, "alice", net.ID, "nickserv", "test-sasl-password"); err != nil {
		t.Fatal(err)
	}
	if err := client.SetNetworkSASLPassword(ctx, "alice", net.ID, "SCRAM-SHA-512", "scramuser", "test-sasl-password"); err != nil {
		t.Fatal(err)
	}
	if status, err := client.GetNetworkSASL(ctx, "alice", net.ID); err != nil || status.Mechanism != "SCRAM-SHA-512" || status.PlainUsername != "scramuser" {
		t.Fatalf("SCRAM status = %+v, %v", status, err)
	}
	if err := client.SetNetworkSASLPassword(ctx, "alice", net.ID, "DIGEST-MD5", "x", "y"); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("unsupported mechanism: %v", err)
	}
	if err := client.SetNetworkSASLPlain(ctx, "alice", net.ID, "nickserv", "test-sasl-password"); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	httpapi.NewHandler(svc, nil).ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/v1/users/alice/networks/1/sasl", nil))
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "password") || !strings.Contains(rr.Body.String(), `"plain_username":"nickserv"`) {
		t.Fatalf("SASL response: %d %s", rr.Code, rr.Body.String())
	}
	status, err := client.GetNetworkSASL(ctx, "alice", net.ID)
	if err != nil || status.PlainUsername != "nickserv" {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if err := client.ReconnectNetwork(ctx, "alice", net.ID); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("reconnect disabled: %v", err)
	}
	generated, err := client.GenerateNetworkCert(ctx, "alice", net.ID, "ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	if fp, err := client.NetworkCertFingerprints(ctx, "alice", net.ID); err != nil || *fp != *generated {
		t.Fatalf("fingerprints = %+v, %v", fp, err)
	}
	if err := client.ResetNetworkSASL(ctx, "alice", net.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.NetworkCertFingerprints(ctx, "alice", net.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("fingerprints after reset: %v", err)
	}
	if err := svc.SetDeviceCertificates("alice", []adminapi.DeviceCertificate{{ID: 7, Label: "laptop"}}); err != nil {
		t.Fatal(err)
	}
	if certs, err := client.ListDeviceCertificates(ctx, "alice"); err != nil || len(certs) != 1 || certs[0].ID != 7 {
		t.Fatalf("devices = %+v, %v", certs, err)
	}
	if err := client.DeleteDeviceCertificate(ctx, "alice", 7); err != nil {
		t.Fatal(err)
	}
	if certs, err := client.ListDeviceCertificates(ctx, "alice"); err != nil || len(certs) != 0 {
		t.Fatalf("devices after delete = %+v, %v", certs, err)
	}
}
