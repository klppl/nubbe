package main

import (
	"context"
	"net/http"
	"testing"
)

func TestPublicHTTPTimeouts(t *testing.T) {
	srv := listenAndServeHTTP(http.NotFoundHandler(), "test", "tcp", "127.0.0.1:0", nil)
	t.Cleanup(func() { _ = srv.Shutdown(context.Background()) })
	if srv.ReadHeaderTimeout <= 0 || srv.IdleTimeout <= 0 {
		t.Fatalf("missing public HTTP timeouts: header=%s idle=%s", srv.ReadHeaderTimeout, srv.IdleTimeout)
	}
	if srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Fatal("public HTTP timeouts must leave request bodies and responses unrestricted")
	}
}
