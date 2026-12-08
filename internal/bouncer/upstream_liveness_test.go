package bouncer

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/internal/engineproto"
)

const (
	testPingInterval = 200 * time.Millisecond
	testPingTimeout  = 200 * time.Millisecond
)

// expectLivenessPing reads from the server side until nubbed sends its
// liveness PING.
func expectLivenessPing(t *testing.T, c ircConn) {
	t.Helper()
	readAllUntil(t, c, "liveness PING", func(msg *irc.Message) bool {
		return msg.Command == "PING" && len(msg.Params) == 1 && msg.Params[0] == livenessToken
	})
}

// expectClosed reads from the server side until nubbed closes the
// connection.
func expectClosed(t *testing.T, c ircConn) {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	for {
		if _, err := c.ReadMessage(); err != nil {
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				t.Fatalf("connection still open")
			}
			return
		}
	}
}

func TestUpstreamLiveness_hungServer(t *testing.T) {
	db := createTempSqliteDB(t)
	dbUser := createTestUser(t, db)
	network, upstream := createTestUpstream(t, db, dbUser)
	defer upstream.Close()

	srv := NewServer(db)
	srv.Logger = newDebugLogger(t)
	srv.upstreamPingInterval = testPingInterval
	srv.upstreamPingTimeout = testPingTimeout
	if err := srv.Start(); err != nil {
		t.Fatalf("failed to start server: %v", err)
	}
	defer srv.Shutdown()

	uc := mustAccept(t, upstream)
	defer uc.Close()
	registerUpstreamConn(t, uc)

	// A server that answers keeps the connection, and the PONG is not
	// relayed to clients. The server answers liveness PINGs until stop is
	// closed, then goes silent.
	stop := make(chan struct{})
	answered := make(chan struct{}, 16)
	closed := make(chan error, 1)
	go func() {
		for {
			msg, err := uc.ReadMessage()
			if err != nil {
				closed <- err
				return
			}
			if msg.Command != "PING" || len(msg.Params) != 1 || msg.Params[0] != livenessToken {
				continue
			}
			select {
			case <-stop:
				continue
			default:
			}
			uc.WriteMessage(&irc.Message{Prefix: testServerPrefix, Command: "PONG", Params: []string{"nubbe-test-server", livenessToken}})
			answered <- struct{}{}
		}
	}()

	dc := createTestDownstream(t, srv)
	defer dc.Close()
	registerDownstreamConn(t, dc, network)
	for range 2 {
		select {
		case <-answered:
		case <-time.After(10 * time.Second):
			t.Fatal("no liveness PING")
		}
	}
	for _, msg := range roundtrip(t, dc) {
		if msg.Command == "PONG" {
			t.Errorf("liveness PONG relayed to the client: %v", msg)
		}
	}

	// A server that stops answering is dropped
	close(stop)
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("connection to a silent server still open")
	}

	u := srv.getUser(testUsername)
	var lastErr error
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		lastErr, _ = callUser(context.Background(), u, func(ctx context.Context, u *user) (error, error) {
			if net := u.getNetworkByID(network.ID); net != nil {
				return net.lastError, nil
			}
			return nil, nil
		})
		if lastErr != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if lastErr == nil || !strings.Contains(lastErr.Error(), errPingTimeout.Error()) {
		t.Errorf("network error = %v, want ping timeout", lastErr)
	}
}

func TestUpstreamLiveness_engineSessionClosed(t *testing.T) {
	env := newEngineTestEnv(t, func(env *engineTestEnv) {
		env.pingInterval = testPingInterval
		env.pingTimeout = testPingTimeout
	}, nil)
	defer env.srv.Shutdown()

	req := env.engine.next(t, engineproto.OpConnect)
	uc := req.reply(t, &engineproto.Reply{OK: true})
	registerUpstreamConn(t, uc)

	// The stream stays open but the server behind it is silent: nubbed
	// closes the engine session, so the next connect dials fresh instead
	// of resuming the dead one
	expectLivenessPing(t, uc)
	closeReq := env.engine.next(t, engineproto.OpClose)
	if want := engineproto.SessionID(env.user.ID, env.network.ID); closeReq.Session != want {
		t.Errorf("closed session %q, want %q", closeReq.Session, want)
	}
	closeReq.reply(t, &engineproto.Reply{OK: true})
	expectClosed(t, uc)
}
