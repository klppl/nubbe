package bouncer

import (
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
)

func TestAdminServiceNetworkAuth(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	network, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Addr: ptr("irc+insecure://" + ln.Addr().String())})
	if err != nil {
		t.Fatal(err)
	}
	first := mustAccept(t, ln)
	defer first.Close()
	registerUpstreamConn(t, first)
	connected := func(s *adminapi.NetworkStatus) bool { return s.State == adminapi.Connected }
	before := waitNetwork(t, svc, testUsername, network.ID, connected)

	if err := svc.SetNetworkSASLPlain(ctx, testUsername, network.ID, "nickserv", "test-sasl-password"); err != nil {
		t.Fatal(err)
	}
	status, err := svc.GetNetworkSASL(ctx, testUsername, network.ID)
	if err != nil || status.Mechanism != "PLAIN" || status.PlainUsername != "nickserv" || status.HasCert {
		t.Fatalf("SASL status = %+v, %v", status, err)
	}
	after, err := svc.GetNetwork(ctx, testUsername, network.ID)
	if err != nil || after.State != adminapi.Connected || !after.ConnectedSince.Equal(before.ConnectedSince) {
		t.Fatalf("SASL update changed the active connection: %+v, %v", after, err)
	}
	u, err := srv.db.GetUser(ctx, testUsername)
	if err != nil {
		t.Fatal(err)
	}
	records, err := srv.db.ListNetworks(ctx, u.ID)
	if err != nil || len(records) != 1 || records[0].SASL.Plain.Password != "test-sasl-password" {
		t.Fatalf("SASL credentials were not persisted: %v", err)
	}

	if err := svc.ReconnectNetwork(ctx, testUsername, network.ID); err != nil {
		t.Fatal(err)
	}
	second := mustAccept(t, ln)
	defer second.Close()
	expectMessage(t, second, "CAP")
	expectMessage(t, second, "NICK")
	expectMessage(t, second, "USER")
	send := func(command string, params ...string) {
		t.Helper()
		if err := second.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: command, Params: params}); err != nil {
			t.Fatal(err)
		}
	}
	send("CAP", "*", "LS", "sasl=PLAIN")
	expectMessage(t, second, "CAP")
	send("CAP", "*", "ACK", "sasl")
	if msg := expectMessage(t, second, "AUTHENTICATE"); len(msg.Params) != 1 || msg.Params[0] != "PLAIN" {
		t.Fatal("upstream did not request SASL PLAIN")
	}
	send("AUTHENTICATE", "+")
	msg := expectMessage(t, second, "AUTHENTICATE")
	if len(msg.Params) != 1 || msg.Params[0] != base64.StdEncoding.EncodeToString([]byte("\x00nickserv\x00test-sasl-password")) {
		t.Fatal("upstream did not receive the new SASL credentials")
	}
	send(irc.RPL_SASLSUCCESS, testUsername, "SASL authentication successful")
	expectMessage(t, second, "CAP")
	send(irc.RPL_WELCOME, testUsername, "Welcome")
	after = waitNetwork(t, svc, testUsername, network.ID, connected)
	if !after.ConnectedSince.After(before.ConnectedSince) {
		t.Fatal("connection was not replaced")
	}
	if err := svc.UpdateNetwork(ctx, testUsername, network.ID, adminapi.NetworkParams{Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	if err := svc.ReconnectNetwork(ctx, testUsername, network.ID); !errors.Is(err, adminapi.ErrInvalid) {
		t.Fatalf("reconnect disabled: %v", err)
	}

	fp, err := svc.GenerateNetworkCert(ctx, testUsername, network.ID, "ed25519", 0)
	if err != nil {
		t.Fatal(err)
	}
	status, err = svc.GetNetworkSASL(ctx, testUsername, network.ID)
	if err != nil || status.Mechanism != "EXTERNAL" || !status.HasCert || status.PlainUsername != "" {
		t.Fatalf("SASL status = %+v, %v", status, err)
	}
	records, err = srv.db.ListNetworks(ctx, u.ID)
	if err != nil || len(records) != 1 || len(records[0].SASL.External.PrivKeyBlob) == 0 || records[0].SASL.Plain.Password != "" {
		t.Fatalf("client certificate was not persisted or PLAIN credentials survived: %v", err)
	}
	hash := sha512.Sum512(records[0].SASL.External.CertBlob)
	if fp.SHA512 != hex.EncodeToString(hash[:]) || len(fp.SHA1) != 40 || len(fp.SHA256) != 64 {
		t.Fatalf("invalid fingerprints: %+v", fp)
	}
	if got, err := svc.NetworkCertFingerprints(ctx, testUsername, network.ID); err != nil || *got != *fp {
		t.Fatalf("certificate fingerprints = %+v, %v", got, err)
	}
	if err := svc.ResetNetworkSASL(ctx, testUsername, network.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.NetworkCertFingerprints(ctx, testUsername, network.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("fingerprint after reset: %v", err)
	}
}

func TestAdminServiceDeviceCertificatesAndOfflineSASL(t *testing.T) {
	ctx := context.Background()
	db := createTempSqliteDB(t)
	srv := NewServer(db)
	svc := srv.AdminService()
	u := database.NewUser("alice")
	if err := db.StoreUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	record := database.NewNetwork("ircs://irc.example.org")
	if err := db.StoreNetwork(ctx, u.ID, record); err != nil {
		t.Fatal(err)
	}
	if err := svc.SetNetworkSASLPlain(ctx, u.Username, record.ID, "offline", "test-password"); err != nil {
		t.Fatal(err)
	}
	if status, err := svc.GetNetworkSASL(ctx, u.Username, record.ID); err != nil || status.PlainUsername != "offline" {
		t.Fatalf("offline SASL status = %+v, %v", status, err)
	}
	other := database.NewUser("other")
	if err := db.StoreUser(ctx, other); err != nil {
		t.Fatal(err)
	}
	hash := sha512.Sum512([]byte("test certificate"))
	cert := &database.DeviceCertificate{Label: "laptop", Fingerprint: hash[:], LastUsed: time.Now()}
	if err := db.StoreDeviceCertificate(ctx, u.ID, cert); err != nil {
		t.Fatal(err)
	}
	certs, err := svc.ListDeviceCertificates(ctx, u.Username)
	if err != nil || len(certs) != 1 || certs[0].ID != cert.ID || certs[0].Fingerprint != hex.EncodeToString(hash[:]) {
		t.Fatalf("device certificates = %+v, %v", certs, err)
	}
	if err := svc.DeleteDeviceCertificate(ctx, other.Username, cert.ID); !errors.Is(err, adminapi.ErrNotFound) {
		t.Fatalf("cross-user delete: %v", err)
	}
	if err := svc.DeleteDeviceCertificate(ctx, u.Username, cert.ID); err != nil {
		t.Fatal(err)
	}
	if certs, err := svc.ListDeviceCertificates(ctx, u.Username); err != nil || len(certs) != 0 {
		t.Fatalf("device certificates after delete = %+v, %v", certs, err)
	}
}
