package main

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/klppl/nubbe/internal/engine"
)

func TestCheckMetricsAddr(t *testing.T) {
	for _, tt := range []struct {
		addr     string
		insecure bool
		ok       bool
	}{
		{"127.0.0.1:9101", false, true},
		{"[::1]:9101", false, true},
		{"localhost:9101", false, true},
		{"0.0.0.0:9101", false, false},
		{"0.0.0.0:9101", true, true},
		{"nohost", false, false},
	} {
		if err := checkMetricsAddr(tt.addr, tt.insecure); (err == nil) != tt.ok {
			t.Errorf("checkMetricsAddr(%q, %v) = %v, want ok %v", tt.addr, tt.insecure, err, tt.ok)
		}
	}
}

func TestServeMetrics(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		serveMetrics(ctx, listener, engine.New(engine.Options{}), slog.New(slog.DiscardHandler))
		close(done)
	}()
	resp, err := http.Get("http://" + listener.Addr().String() + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, want := range []string{`nubbe_engine_sessions{state="attached"} 0`, "nubbe_engine_dial_errors_total 0", "go_goroutines"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("metrics missing %q", want)
		}
	}
	cancel()
	<-done
}
