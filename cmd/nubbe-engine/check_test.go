package main

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/engine"
	"github.com/klppl/nubbe/internal/engineproto"
)

func tempSocketPath(t *testing.T) string {
	t.Helper()
	// Use a short path on platforms with a small sockaddr_un.
	dir, err := os.MkdirTemp("/tmp", "nubbe-check-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return filepath.Join(dir, "engine.sock")
}

func TestCheckEngineOK(t *testing.T) {
	path := tempSocketPath(t)
	listener, err := engine.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	e := engine.New(engine.Options{Logger: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("engine failed to shut down")
		}
	})

	if err := checkEngine(context.Background(), path); err != nil {
		t.Fatalf("checkEngine() = %v, want nil", err)
	}
	if stats := e.Stats(); stats.Attached != 0 || stats.Detached != 0 {
		t.Fatalf("checkEngine created sessions: %+v", stats)
	}
}

func TestCheckEngineNoSocket(t *testing.T) {
	path := tempSocketPath(t)
	err := checkEngine(context.Background(), path)
	if err == nil {
		t.Fatal("checkEngine() = nil, want error for missing socket")
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("error is not single-line: %q", err.Error())
	}
}

func TestCheckEngineErrorReply(t *testing.T) {
	path := tempSocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = engineproto.ReadRequest(bufio.NewReader(conn))
		_ = engineproto.WriteReply(conn, &engineproto.Reply{
			Version: engineproto.MinVersion,
			OK:      false,
			Code:    engineproto.CodeInternal,
			Error:   "engine\nbroken",
		})
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})

	err = checkEngine(context.Background(), path)
	if err == nil {
		t.Fatal("checkEngine() = nil, want error")
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("error is not single-line: %q", err.Error())
	}
	if !engineproto.IsCode(err, engineproto.CodeInternal) {
		t.Errorf("error code not preserved: %v", err)
	}
}

func TestCheckEngineTimeout(t *testing.T) {
	path := tempSocketPath(t)
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	hold := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-hold
	}()
	t.Cleanup(func() {
		close(hold)
		listener.Close()
		<-done
	})

	err = checkEngineWithTimeout(context.Background(), path, 100*time.Millisecond)
	if err == nil {
		t.Fatal("checkEngineWithTimeout() = nil, want timeout error")
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("error is not single-line: %q", err.Error())
	}
}
