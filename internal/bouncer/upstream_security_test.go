package bouncer

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
)

// newSelfSignedCert generates a self-signed certificate valid for localhost.
func newSelfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// newTLSListener starts a TLS listener on localhost serving cert. Accepted
// connections complete the handshake and are then closed.
func newTLSListener(t *testing.T, cert tls.Certificate) net.Listener {
	t.Helper()
	ln, err := tls.Listen("tcp", "localhost:0", &tls.Config{
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"irc"},
	})
	if err != nil {
		t.Fatalf("failed to create TLS listener: %v", err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				c.(*tls.Conn).Handshake()
			}()
		}
	}()
	return ln
}

func dialWithUpstreamTLSConfig(t *testing.T, ln net.Listener, record *database.Network) error {
	t.Helper()
	tlsConfig, err := upstreamTLSConfig(record, "localhost")
	if err != nil {
		t.Fatalf("upstreamTLSConfig() failed: %v", err)
	}
	dialer := &tls.Dialer{NetDialer: &net.Dialer{Timeout: 5 * time.Second}, Config: tlsConfig}
	c, err := dialer.DialContext(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		return err
	}
	c.Close()
	return nil
}

func TestUpstreamTLSConfig(t *testing.T) {
	cert := newSelfSignedCert(t)
	ln := newTLSListener(t, cert)

	sha256Sum := sha256.Sum256(cert.Certificate[0])
	sha512Sum := sha512.Sum512(cert.Certificate[0])
	goodFP256 := "sha-256:" + hex.EncodeToString(sha256Sum[:])
	goodFP512 := "sha-512:" + hex.EncodeToString(sha512Sum[:])
	badFP := "sha-256:" + strings.Repeat("00", 32)

	for _, tc := range []struct {
		name       string
		skipVerify bool
		certFP     string
		wantErr    bool
	}{
		{name: "default rejects self-signed", wantErr: true},
		{name: "skip-verify accepts self-signed", skipVerify: true},
		{name: "pinned sha-256", certFP: goodFP256},
		{name: "pinned sha-512", certFP: goodFP512},
		{name: "wrong pin", certFP: badFP, wantErr: true},
		{name: "pinning takes precedence over skip-verify", certFP: badFP, skipVerify: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := database.NewNetwork("ircs://" + ln.Addr().String())
			record.TLSInsecureSkipVerify = tc.skipVerify
			record.CertFP = tc.certFP
			err := dialWithUpstreamTLSConfig(t, ln, record)
			if tc.wantErr && err == nil {
				t.Errorf("expected TLS handshake to fail")
			} else if !tc.wantErr && err != nil {
				t.Errorf("TLS handshake failed: %v", err)
			}
		})
	}
}

func TestUpstreamTLSConfigFields(t *testing.T) {
	record := database.NewNetwork("ircs://irc.example.org")
	cfg, err := upstreamTLSConfig(record, "irc.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.InsecureSkipVerify || cfg.ServerName != "irc.example.org" || cfg.VerifyPeerCertificate != nil {
		t.Errorf("default config must verify certificates: %+v", cfg)
	}

	record.TLSInsecureSkipVerify = true
	if cfg, err = upstreamTLSConfig(record, "irc.example.org"); err != nil || !cfg.InsecureSkipVerify || cfg.VerifyPeerCertificate != nil {
		t.Errorf("skip-verify config: err=%v %+v", err, cfg)
	}

	record.CertFP = "md5:abcd"
	if _, err := upstreamTLSConfig(record, "irc.example.org"); err == nil {
		t.Errorf("expected error for unsupported fingerprint algorithm")
	}
}

func TestNetworkUpstreamTransport(t *testing.T) {
	for _, tc := range []struct {
		addr       string
		skipVerify bool
		certFP     string
		want       upstreamTransport
	}{
		{"irc.example.org", false, "", upstreamTransportTLS},
		{"ircs://irc.example.org", false, "", upstreamTransportTLS},
		{"ircs://irc.example.org", true, "", upstreamTransportUnverified},
		{"ircs://irc.example.org", true, "sha-256:00", upstreamTransportPinned},
		{"ircs://irc.example.org", false, "sha-256:00", upstreamTransportPinned},
		{"irc+insecure://irc.example.org", false, "", upstreamTransportPlaintext},
		{"irc+insecure://irc.example.org", true, "", upstreamTransportPlaintext},
		{"irc+unix:///run/irc.sock", true, "", upstreamTransportUnix},
	} {
		record := database.NewNetwork(tc.addr)
		record.TLSInsecureSkipVerify = tc.skipVerify
		record.CertFP = tc.certFP
		got, err := networkUpstreamTransport(record)
		if err != nil || got != tc.want {
			t.Errorf("%v (skip-verify=%v, certfp=%q): got %q, %v; want %q", tc.addr, tc.skipVerify, tc.certFP, got, err, tc.want)
		}
	}
}

// newPolicyTestUser returns a user backed by a temporary database, with the
// server configured with the given upstream-insecure policy.
func newPolicyTestUser(t *testing.T, policy config.UpstreamInsecurePolicy, admin bool) *user {
	t.Helper()
	db := createTempSqliteDB(t)
	t.Cleanup(func() { db.Close() })

	record := database.NewUser(testUsername)
	record.Admin = admin
	if err := db.StoreUser(context.Background(), record); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	cfg := *srv.Config()
	cfg.UpstreamInsecure = policy
	srv.SetConfig(&cfg)

	u := newUser(srv, record)
	t.Cleanup(func() {
		for _, network := range u.networks {
			network.stop()
		}
	})
	return u
}

func runNetworkService(u *user, handle func(*serviceContext, []string) error, params ...string) error {
	return handle(&serviceContext{
		Context: context.Background(),
		user:    u,
		srv:     u.srv,
		admin:   u.Admin,
		print:   func(string) {},
	}, params)
}

func TestServiceNetworkUpstreamInsecurePolicy(t *testing.T) {
	type op struct {
		name   string
		params []string
	}
	plaintext := op{"plain-text", []string{"-addr", "irc+insecure://irc.example.org"}}
	skipVerify := op{"skip-verify", []string{"-addr", "ircs://irc.example.org", "-tls-insecure-skip-verify", "true"}}
	pinnedSkip := op{"skip-verify with certfp", []string{"-addr", "ircs://irc.example.org", "-tls-insecure-skip-verify", "true", "-certfp", strings.Repeat("ab", 32)}}
	secure := op{"verified TLS", []string{"-addr", "ircs://irc.example.org"}}

	for _, tc := range []struct {
		policy  config.UpstreamInsecurePolicy
		admin   bool
		allowed bool
	}{
		{config.UpstreamInsecureAllow, false, true},
		{config.UpstreamInsecureAdminOnly, true, true},
		{config.UpstreamInsecureAdminOnly, false, false},
		{config.UpstreamInsecureDeny, true, false},
		{config.UpstreamInsecureDeny, false, false},
	} {
		for _, o := range []op{plaintext, skipVerify, pinnedSkip, secure} {
			insecure := o.name == plaintext.name || o.name == skipVerify.name
			wantOK := tc.allowed || !insecure

			t.Run(string(tc.policy)+"/admin="+map[bool]string{true: "yes", false: "no"}[tc.admin]+"/"+o.name, func(t *testing.T) {
				// Create
				u := newPolicyTestUser(t, tc.policy, tc.admin)
				params := append([]string{"-name", "create", "-enabled", "false"}, o.params...)
				err := runNetworkService(u, handleServiceNetworkCreate, params...)
				if wantOK && err != nil {
					t.Errorf("create: unexpected error: %v", err)
				} else if !wantOK {
					if err == nil {
						t.Errorf("create: expected policy error")
					} else if !strings.Contains(err.Error(), "upstream-insecure "+string(tc.policy)) {
						t.Errorf("create: error does not mention the policy: %v", err)
					}
				}

				// Update a secure network to the tested transport
				if err := runNetworkService(u, handleServiceNetworkCreate, "-name", "update", "-enabled", "false", "-addr", "ircs://irc.example.net"); err != nil {
					t.Fatalf("create secure network: %v", err)
				}
				err = runNetworkService(u, handleServiceNetworkUpdate, append([]string{"update"}, o.params...)...)
				if wantOK && err != nil {
					t.Errorf("update: unexpected error: %v", err)
				} else if !wantOK && err == nil {
					t.Errorf("update: expected policy error")
				}
			})
		}
	}
}

func TestServiceNetworkUpdateLegacyInsecure(t *testing.T) {
	// A network saved before the policy got stricter can still be edited
	// (e.g. disabled), as long as the update doesn't introduce a new insecure
	// transport.
	u := newPolicyTestUser(t, config.UpstreamInsecureDeny, false)

	record := database.NewNetwork("irc+insecure://irc.example.org")
	record.Name = "legacy"
	record.Enabled = false
	if err := u.srv.db.StoreNetwork(context.Background(), u.ID, record); err != nil {
		t.Fatal(err)
	}
	u.networks = append(u.networks, newNetwork(u, record, nil))

	if err := runNetworkService(u, handleServiceNetworkUpdate, "legacy", "-nick", "foo"); err != nil {
		t.Errorf("editing a legacy insecure network: %v", err)
	}
	if err := runNetworkService(u, handleServiceNetworkUpdate, "legacy", "-addr", "ircs://irc.example.org", "-tls-insecure-skip-verify", "true"); err == nil {
		t.Errorf("switching to another insecure transport should be rejected")
	}
	if err := runNetworkService(u, handleServiceNetworkUpdate, "legacy", "-addr", "ircs://irc.example.org"); err != nil {
		t.Errorf("switching to verified TLS: %v", err)
	}
}

func TestConnectToUpstreamPolicyRefused(t *testing.T) {
	for _, addr := range []string{"irc+insecure://127.0.0.1:1", "ircs://127.0.0.1:1"} {
		u := newPolicyTestUser(t, config.UpstreamInsecureDeny, true)
		record := database.NewNetwork(addr)
		record.Name = "refused"
		record.TLSInsecureSkipVerify = true
		network := newNetwork(u, record, nil)

		_, err := connectToUpstream(context.Background(), network)
		if err == nil || !strings.Contains(err.Error(), "refused by server policy") {
			t.Errorf("%v: expected policy refusal, got %v", addr, err)
		}
	}
}

func TestServer_upstreamTLSInsecureSkipVerify(t *testing.T) {
	cert := newSelfSignedCert(t)

	run := func(t *testing.T, skipVerify bool) {
		db := createTempSqliteDB(t)
		user := createTestUser(t, db)

		ln, err := tls.Listen("tcp", "localhost:0", &tls.Config{
			Certificates: []tls.Certificate{cert},
			NextProtos:   []string{"irc"},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()

		network := database.NewNetwork("ircs://" + ln.Addr().String())
		network.Name = "testnet"
		network.TLSInsecureSkipVerify = skipVerify
		if err := db.StoreNetwork(context.Background(), user.ID, network); err != nil {
			t.Fatal(err)
		}

		srv := NewServer(db)
		srv.Logger = newDebugLogger(t)
		if err := srv.Start(); err != nil {
			t.Fatalf("failed to start server: %v", err)
		}
		defer srv.Shutdown()

		c, err := ln.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(10 * time.Second))
		handshakeErr := c.(*tls.Conn).Handshake()

		if !skipVerify {
			if handshakeErr == nil {
				t.Fatalf("expected the bouncer to reject the self-signed certificate")
			}
			return
		}
		if handshakeErr != nil {
			t.Fatalf("TLS handshake failed: %v", handshakeErr)
		}
		c.SetDeadline(time.Time{})
		uc := newNetIRCConn(c)
		registerUpstreamConn(t, uc)
	}

	t.Run("default", func(t *testing.T) { run(t, false) })
	t.Run("skip-verify", func(t *testing.T) { run(t, true) })
}
