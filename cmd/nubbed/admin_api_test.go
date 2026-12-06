package main

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/config"
)

func TestResolveAdminAPIPath(t *testing.T) {
	u, err := url.Parse("unix+adminapi://")
	if err != nil {
		t.Fatal(err)
	}
	got, err := resolveAdminAPIPath(u)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != config.DefaultUnixAdminAPIPath {
		t.Fatalf("got %q, want %q", got, config.DefaultUnixAdminAPIPath)
	}

	u, err = url.Parse("unix+adminapi:///tmp/nubbe-api.sock")
	if err != nil {
		t.Fatal(err)
	}
	got, err = resolveAdminAPIPath(u)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "/tmp/nubbe-api.sock" {
		t.Fatalf("got %q, want /tmp/nubbe-api.sock", got)
	}

	for _, bad := range []string{
		"http://127.0.0.1:8080",
		"https://127.0.0.1:8443",
		"http+adminapi://127.0.0.1:8080",
		"tcp://127.0.0.1:8080",
	} {
		u, err := url.Parse(bad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := resolveAdminAPIPath(u); err == nil {
			t.Errorf("expected error for non-unix scheme %q", bad)
		}
	}
}

func TestOpenAdminAPIListenerPermissionsAndStaleSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "nb")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	sockPath := filepath.Join(dir, "adminapi")
	u, err := url.Parse("unix+adminapi://" + sockPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Fresh bind has exact mode 0600 and serves httpapi requests.
	ln, gotPath, err := openAdminAPIListener(u)
	if err != nil {
		t.Fatalf("openAdminAPIListener: %v", err)
	}
	if gotPath != sockPath {
		t.Fatalf("gotPath = %q, want %q", gotPath, sockPath)
	}
	info, err := os.Lstat(sockPath)
	if err != nil {
		t.Fatalf("Lstat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket mode = %04o, want 0600", perm)
	}

	// 2. While active, another openAdminAPIListener refuses to clobber it.
	if ln2, _, err := openAdminAPIListener(u); err == nil {
		_ = ln2.Close()
		t.Fatalf("expected error when socket is already in use")
	}

	// 3. Serve requests and gracefully close.
	svc := memory.New(memory.Options{Hostname: "test.local", BcryptCost: bcrypt.MinCost})
	httpSrv := newAdminAPIServer(svc, nil)
	done := make(chan error, 1)
	go func() { done <- httpSrv.Serve(ln) }()

	client := httpapi.NewClient(sockPath)
	defer client.CloseIdleConnections()
	st, err := client.ServerStatus(context.Background())
	if err != nil {
		t.Fatalf("ServerStatus: %v", err)
	}
	if st.Hostname != "test.local" {
		t.Fatalf("Hostname = %q, want test.local", st.Hostname)
	}

	if err := httpSrv.Close(); err != nil {
		t.Fatalf("httpSrv.Close: %v", err)
	}
	if err := <-done; err != http.ErrServerClosed {
		t.Fatalf("Serve returned %v, want http.ErrServerClosed", err)
	}

	// 4. Stale socket (not unlinked on crash) is cleaned up and re-bound.
	staleLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("create stale socket: %v", err)
	}
	staleLn.(*net.UnixListener).SetUnlinkOnClose(false)
	_ = staleLn.Close()

	ln3, _, err := openAdminAPIListener(u)
	if err != nil {
		t.Fatalf("openAdminAPIListener over stale socket: %v", err)
	}
	defer ln3.Close()
	info, err = os.Lstat(sockPath)
	if err != nil {
		t.Fatalf("Lstat after stale rebind: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("rebound socket mode = %04o, want 0600", perm)
	}

	// 5. Non-socket regular file is never overwritten.
	regPath := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(regPath, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	uReg, _ := url.Parse("unix+adminapi://" + regPath)
	if ln4, _, err := openAdminAPIListener(uReg); err == nil {
		_ = ln4.Close()
		t.Fatalf("expected error for non-socket file")
	}
}
