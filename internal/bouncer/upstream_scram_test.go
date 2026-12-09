package bouncer

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"hash"
	"net"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
)

// scramServer plays the server side of SCRAM (RFC 5802) for one login.
func scramServer(t *testing.T, c ircConn, mech, username, password string) {
	t.Helper()
	h := sha256.New
	if mech == "SCRAM-SHA-512" {
		h = sha512.New
	}
	mac := func(h func() hash.Hash, key []byte, s string) []byte {
		m := hmac.New(h, key)
		m.Write([]byte(s))
		return m.Sum(nil)
	}
	read := func() string {
		t.Helper()
		msg := expectMessage(t, c, "AUTHENTICATE")
		b, err := base64.StdEncoding.DecodeString(msg.Params[0])
		if err != nil {
			t.Fatalf("AUTHENTICATE %q: %v", msg.Params[0], err)
		}
		return string(b)
	}
	send := func(s string) {
		c.WriteMessage(&irc.Message{Command: "AUTHENTICATE", Params: []string{base64.StdEncoding.EncodeToString([]byte(s))}})
	}

	if msg := expectMessage(t, c, "AUTHENTICATE"); msg.Params[0] != mech {
		t.Fatalf("mechanism = %v, want %v", msg.Params[0], mech)
	}
	c.WriteMessage(&irc.Message{Command: "AUTHENTICATE", Params: []string{"+"}})

	clientFirst := read()
	bare, ok := strings.CutPrefix(clientFirst, "n,,")
	if !ok || !strings.HasPrefix(bare, "n="+username+",r=") {
		t.Fatalf("client first = %q", clientFirst)
	}
	nonce := strings.TrimPrefix(bare, "n="+username+",r=") + "server"
	salt := []byte("some salt")
	serverFirst := "r=" + nonce + ",s=" + base64.StdEncoding.EncodeToString(salt) + ",i=4096"
	send(serverFirst)

	clientFinal := read()
	withoutProof, proofB64, ok := strings.Cut(clientFinal, ",p=")
	if !ok || withoutProof != "c=biws,r="+nonce {
		t.Fatalf("client final = %q", clientFinal)
	}
	salted, _ := pbkdf2.Key(h, password, salt, 4096, h().Size())
	clientKey := mac(h, salted, "Client Key")
	sum := h()
	sum.Write(clientKey)
	authMessage := bare + "," + serverFirst + "," + withoutProof
	sig := mac(h, sum.Sum(nil), authMessage)
	proof, _ := base64.StdEncoding.DecodeString(proofB64)
	for i := range proof {
		proof[i] ^= sig[i]
	}
	if !hmac.Equal(proof, clientKey) {
		t.Fatal("invalid SCRAM client proof")
	}
	send("v=" + base64.StdEncoding.EncodeToString(mac(h, mac(h, salted, "Server Key"), authMessage)))
	if msg := expectMessage(t, c, "AUTHENTICATE"); msg.Params[0] != "+" {
		t.Fatalf("final AUTHENTICATE = %v", msg)
	}
	c.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: irc.RPL_SASLSUCCESS, Params: []string{testUsername, "SASL authentication successful"}})
}

func TestUpstreamSASLSCRAM(t *testing.T) {
	for _, mech := range []string{"SCRAM-SHA-256", "SCRAM-SHA-512"} {
		t.Run(mech, func(t *testing.T) {
			_, svc := startAdminTestServer(t)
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
			network, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Addr: ptr("irc+insecure://" + ln.Addr().String()), Enabled: ptr(false)})
			if err != nil {
				t.Fatal(err)
			}
			if err := svc.SetNetworkSASLPassword(ctx, testUsername, network.ID, "SCRAM-SHA-1", "acct", "pw"); !errors.Is(err, adminapi.ErrInvalid) {
				t.Fatalf("SCRAM-SHA-1: err = %v", err)
			}
			if err := svc.SetNetworkSASLPassword(ctx, testUsername, network.ID, mech, "acct", "pencil,=x"); err != nil {
				t.Fatal(err)
			}
			status, err := svc.GetNetworkSASL(ctx, testUsername, network.ID)
			if err != nil || status.Mechanism != mech || status.PlainUsername != "acct" {
				t.Fatalf("status = %+v, %v", status, err)
			}
			if err := svc.UpdateNetwork(ctx, testUsername, network.ID, adminapi.NetworkParams{Enabled: ptr(true)}); err != nil {
				t.Fatal(err)
			}

			uc := mustAccept(t, ln)
			defer uc.Close()
			expectMessage(t, uc, "CAP")
			expectMessage(t, uc, "NICK")
			expectMessage(t, uc, "USER")
			uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "CAP", Params: []string{"*", "LS", "sasl=PLAIN,SCRAM-SHA-256,SCRAM-SHA-512"}})
			expectMessage(t, uc, "CAP")
			uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "CAP", Params: []string{"*", "ACK", "sasl"}})
			scramServer(t, uc, mech, "acct", "pencil,=x")
			if msg := expectMessage(t, uc, "CAP"); msg.Params[0] != "END" {
				t.Fatalf("want CAP END, got %v", msg)
			}
		})
	}
}

func TestServiceSASLSetSCRAM(t *testing.T) {
	srv, svc := startAdminTestServer(t)
	ctx := context.Background()
	if _, err := svc.CreateUser(ctx, testUsername, adminapi.UserParams{Password: ptr(testPassword)}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateNetwork(ctx, testUsername, adminapi.NetworkParams{Addr: ptr("ircs://irc.example.org"), Name: ptr("ex"), Enabled: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	u := srv.getUser(testUsername)
	for _, tc := range []struct{ line, want string }{
		{"sasl set-scram -network ex acct pw", "SCRAM-SHA-256 credentials saved"},
		{"sasl status -network ex", `SASL SCRAM-SHA-256 enabled with username "acct"`},
		{"sasl set-scram -network ex -sha512 acct pw", "SCRAM-SHA-512 credentials saved"},
		{"sasl status -network ex", `SASL SCRAM-SHA-512 enabled with username "acct"`},
	} {
		out, err := runServiceAs(t, srv, u, tc.line)
		if err != nil || len(out) == 0 || out[0] != tc.want {
			t.Errorf("%q = %q, %v; want %q", tc.line, out, err, tc.want)
		}
	}
	if _, err := runServiceAs(t, srv, u, "sasl set-scram -network ex acct"); err == nil {
		t.Error("missing password: want an error")
	}
}
