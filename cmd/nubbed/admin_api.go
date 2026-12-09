package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/adminapi/httpapi"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/internal/engine"
)

// resolveAdminAPIPath validates u and returns the Unix socket path for the
// unix+adminapi listener. Any non-Unix / TCP scheme is rejected because the
// admin HTTP API has no authentication layer.
func resolveAdminAPIPath(u *url.URL) (string, error) {
	if u.Scheme != "unix+adminapi" {
		return "", fmt.Errorf("admin API listener only supports unix+adminapi:// (refusing %q)", u.Scheme)
	}
	path := u.Host + u.Path
	if path == "" {
		path = config.DefaultUnixAdminAPIPath
	}
	return path, nil
}

// openAdminAPIListener binds the Unix domain socket for unix+adminapi:// with
// mode 0600. It removes stale sockets after checking whether another process
// is listening, refuses to overwrite non-socket files, and sets a restrictive
// umask around bind so the socket is never created with wider permissions.
func openAdminAPIListener(u *url.URL) (net.Listener, string, error) {
	path, err := resolveAdminAPIPath(u)
	if err != nil {
		return nil, "", err
	}

	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, "", fmt.Errorf("refusing to overwrite non-socket file %q", path)
		}
		if conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond); dialErr == nil {
			_ = conn.Close()
			return nil, "", fmt.Errorf("unix socket %q is already in use", path)
		} else if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, os.ErrNotExist) {
			return nil, "", fmt.Errorf("probe unix socket %q: %w", path, dialErr)
		}
		if err := os.Remove(path); err != nil {
			return nil, "", fmt.Errorf("remove stale unix socket %q: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("stat unix socket %q: %w", path, err)
	}

	ln, err := listenUnixPrivate(path)
	if err != nil {
		return nil, "", err
	}

	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, "", fmt.Errorf("chmod unix socket %q: %w", path, err)
	}
	return ln, path, nil
}

func newAdminAPIServer(svc adminapi.Service, apiLogger *slog.Logger) *http.Server {
	return &http.Server{
		Handler: httpapi.NewHandler(svc, apiLogger),
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			actor := adminapi.AuditActor{Surface: "unix", Name: "operator"}
			if uc, ok := conn.(*net.UnixConn); ok {
				if uid, err := engine.PeerUID(uc); err == nil {
					actor.Name = "uid:" + strconv.Itoa(uid)
				}
			}
			return adminapi.WithAuditActor(ctx, actor)
		},
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
}

// listenAndServeAdminAPI starts the JSON admin HTTP API on a unix+adminapi://
// Unix domain socket (mode 0600). The returned server must be closed on
// shutdown.
//
// SECURITY: The admin HTTP API trusts every caller that can connect to the
// socket as a full administrator. Only Unix domain sockets are permitted.
func listenAndServeAdminAPI(srv *bouncer.Server, label string, u *url.URL) *http.Server {
	ln, path, err := openAdminAPIListener(u)
	if err != nil {
		fatal("failed to start admin API listener", "listen", label, "err", err)
	}

	apiLogger := logger.With("component", "adminapi", "listen", label)
	httpSrv := newAdminAPIServer(srv.AdminService(), apiLogger)

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()

	apiLogger.Info("admin API listening", "path", path)
	return httpSrv
}
