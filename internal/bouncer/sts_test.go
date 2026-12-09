package bouncer

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
)

func TestParseSTSValue(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    stsValue
		wantErr bool
	}{
		{in: "port=6697", want: stsValue{port: 6697}},
		{in: "duration=300,port=6697,preload", want: stsValue{port: 6697, duration: 300 * time.Second, hasDuration: true}},
		{in: "duration=0", want: stsValue{hasDuration: true}},
		{in: "port=0", wantErr: true},
		{in: "port=70000", wantErr: true},
		{in: "duration=-1", wantErr: true},
		{in: "duration=abc", wantErr: true},
		{in: "unknown=1", want: stsValue{}},
	} {
		got, err := parseSTSValue(tc.in)
		if (err != nil) != tc.wantErr || (!tc.wantErr && got != tc.want) {
			t.Errorf("parseSTSValue(%q) = %+v, %v; want %+v (error: %v)", tc.in, got, err, tc.want, tc.wantErr)
		}
	}
}

func TestUpstreamSTS(t *testing.T) {
	ctx := context.Background()
	if !database.SqliteEnabled {
		t.Skip("SQLite support is disabled")
	}
	dbPath := filepath.Join(t.TempDir(), "nubbe.db")
	db, err := database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	user := createTestUser(t, db)
	network, plain := createTestUpstream(t, db, user)
	t.Cleanup(func() { plain.Close() })

	cert := newSelfSignedCert(t)
	secure, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { secure.Close() })
	tlsPort := secure.Addr().(*net.TCPAddr).Port
	// The upgraded connection verifies the certificate: pin the test one.
	sum := sha256.Sum256(cert.Certificate[0])
	network.CertFP = "sha-256:" + hex.EncodeToString(sum[:])
	if err := db.StoreNetwork(ctx, user.ID, network); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}

	// Plain text: the server asks for TLS; the duration is ignored there.
	pc := mustAccept(t, plain)
	expectMessage(t, pc, "CAP")
	pc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "CAP", Params: []string{"*", "LS", fmt.Sprintf("sts=port=%d,duration=3600", tlsPort)}})
	pc.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		if _, err := pc.ReadMessage(); err != nil {
			break // closed by the bouncer
		}
	}
	pc.Close()
	if p, err := db.GetNetworkSTS(ctx, network.ID); err != nil || p != nil {
		t.Fatalf("policy stored from plain text: %+v, %v", p, err)
	}

	// The bouncer reconnects over TLS right away, and stores the policy.
	acceptTLS := func() ircConn {
		t.Helper()
		done := make(chan ircConn, 1)
		go func() { done <- mustAccept(t, secure) }()
		select {
		case c := <-done:
			return c
		case <-time.After(10 * time.Second):
			t.Fatal("no TLS connection")
			return nil
		}
	}
	tc := acceptTLS()
	registerUpstreamConnCaps(t, tc, "sts=port=1,duration=3600")
	roundtrip(t, tc)
	p, err := db.GetNetworkSTS(ctx, network.ID)
	if err != nil || p == nil || p.Host != "127.0.0.1" || p.Port != tlsPort || time.Until(p.ExpiresAt) < 59*time.Minute {
		t.Fatalf("stored policy = %+v, %v", p, err)
	}
	srv.Shutdown() // closes db
	tc.Close()

	// A new process uses the stored policy: TLS straight away.
	db, err = database.OpenSqliteDB(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	srv = NewServer(db)
	srv.Logger = newDebugLogger(t)
	// upstream-insecure deny judges the network by the TLS address the
	// policy gives, not by its irc+insecure:// address.
	cfg := *srv.Config()
	cfg.UpstreamInsecure = config.UpstreamInsecureDeny
	srv.SetConfig(&cfg)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer srv.Shutdown()
	tc = acceptTLS()
	defer tc.Close()
	// duration=0 clears the policy.
	registerUpstreamConnCaps(t, tc, "sts=duration=0")
	roundtrip(t, tc)
	if p, err := db.GetNetworkSTS(ctx, network.ID); err != nil || p != nil {
		t.Fatalf("policy after duration=0 = %+v, %v", p, err)
	}
}
