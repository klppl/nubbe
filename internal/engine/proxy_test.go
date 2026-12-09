package engine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
	"github.com/klppl/nubbe/internal/upstreamproxy/proxytest"
)

func TestProxyDial(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	proxy := proxytest.New(t, "tor", "pw")
	proxy.Route("irc.example.onion:6667", addr)

	dial := &engineproto.DialOptions{Addr: "irc.example.onion:6667", Proxy: "socks5://tor:pw@" + proxy.Addr}
	stream, rep := connect(t, client, dial)
	if rep.Version != 2 {
		t.Errorf("reply version = %d, want 2", rep.Version)
	}
	server := accept()
	stream.send("NICK onion")
	server.expect("NICK onion")
	server.send(":irc 001 onion :Welcome")
	if line := stream.read(); line != ":irc 001 onion :Welcome" {
		t.Fatalf("stream got %q", line)
	}
	if got := proxy.Requests(); len(got) != 1 || got[0] != "irc.example.onion:6667" {
		t.Errorf("proxy requests = %v, want the unresolved name", got)
	}

	// A different proxy is a different fingerprint: a fresh connection
	// replaces the session
	other := *dial
	other.Proxy = "socks5://tor:other@" + proxy.Addr
	if dial.Fingerprint() == other.Fingerprint() {
		t.Error("proxy is not part of the fingerprint")
	}
}

func TestProxyDialTLS(t *testing.T) {
	fixture := httptest.NewTLSServer(nil)
	t.Cleanup(fixture.Close)
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, &tls.Config{Certificates: fixture.TLS.Certificates})
	proxy := proxytest.New(t, "", "")
	proxy.Route("irc.example.onion:6697", addr)

	dial := &engineproto.DialOptions{
		Addr:  "irc.example.onion:6697",
		TLS:   &engineproto.TLSOptions{ServerName: "irc.example.onion", CertFP: fmt.Sprintf("sha-256:%x", sha256.Sum256(fixture.Certificate().Raw))},
		Proxy: "socks5://" + proxy.Addr,
	}
	result := make(chan error, 1)
	go func() {
		conn, _, err := client.Connect(context.Background(), "one", dial)
		if err == nil {
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(testTimeout))
			_, err = io.WriteString(conn, "NICK tls\r\n")
		}
		result <- err
	}()
	accept().expect("NICK tls")
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestProxyDialFailure(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	proxy := proxytest.New(t, "", "")
	// No route: the proxy answers "host unreachable"
	_, _, err := client.Connect(context.Background(), "one", &engineproto.DialOptions{Addr: "nowhere.onion:6667", Proxy: "socks5://" + proxy.Addr})
	if !engineproto.IsCode(err, engineproto.CodeDialFailed) {
		t.Fatalf("Connect = %v, want a dial failure", err)
	}
}

// A version 1 request cannot carry a proxy: an engine must not dial
// directly when nubbed asked for a proxy.
func TestProxyNeedsVersion2(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	conn, err := net.DialTimeout("unix", client.Path, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(testTimeout))
	io.WriteString(conn, `{"v":1,"op":"connect","session":"one","dial":{"addr":"x:1","proxy":"socks5://127.0.0.1:1"}}`+"\n")
	reply, err := engineproto.ReadReply(bufio.NewReader(conn))
	if err != nil || reply.OK || reply.Code != engineproto.CodeBadRequest || reply.Version != 1 {
		t.Fatalf("reply = %+v, %v", reply, err)
	}
}

// Requests without a proxy stay at version 1, so an older nubbed or engine
// keeps working, and replies echo the request's version.
func TestVersion1Echo(t *testing.T) {
	_, client, _ := testEngine(t, Options{})
	addr, accept := fakeIRC(t, nil)
	_, rep := connect(t, client, &engineproto.DialOptions{Addr: addr})
	accept()
	if rep.Version != 1 {
		t.Errorf("reply version = %d, want 1", rep.Version)
	}
}
