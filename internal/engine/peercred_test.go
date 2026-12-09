package engine

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engineproto"
)

func TestPeerUID(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "s"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := net.Dial("unix", ln.Addr().String())
		if err == nil {
			time.Sleep(100 * time.Millisecond)
			c.Close()
		}
	}()
	conn, err := ln.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	uid, err := peerUID(conn)
	switch runtime.GOOS {
	case "linux", "darwin", "freebsd":
		if err != nil || uid != os.Getuid() {
			t.Fatalf("peerUID = %d, %v; want %d", uid, err, os.Getuid())
		}
	default:
		if !errors.Is(err, errPeerCredUnsupported) {
			t.Fatalf("peerUID error = %v, want unsupported", err)
		}
	}
}

// startEngineAs serves an engine that believes it runs as uid.
func startEngineAs(t *testing.T, uid int, allowed []int) *engineproto.Client {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "engine.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	e := New(Options{AllowedUIDs: allowed, Logger: slog.New(slog.DiscardHandler)})
	e.uid = uid
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.Serve(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	return &engineproto.Client{Path: path, Timeout: testTimeout}
}

func TestPeerCheck(t *testing.T) {
	switch runtime.GOOS {
	case "linux", "darwin", "freebsd":
	default:
		t.Skip("no peer credentials on this platform")
	}
	me := os.Getuid()
	other := me + 1

	// Own user: allowed
	if _, err := startEngineAs(t, me, nil).List(context.Background()); err != nil {
		t.Errorf("own uid: %v", err)
	}
	// Another user: rejected without a reply
	if _, err := startEngineAs(t, other, nil).List(context.Background()); err == nil {
		t.Error("foreign uid accepted")
	}
	// Another user, explicitly allowed
	if _, err := startEngineAs(t, other, []int{me}).List(context.Background()); err != nil {
		t.Errorf("allowed uid: %v", err)
	}
}
