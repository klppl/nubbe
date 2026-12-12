package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/klppl/nubbe/internal/engine"
)

var Version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("nubbe-engine", "error", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", "/run/nubbe-engine/engine.sock", "Unix socket path")
	debug := flag.Bool("debug", false, "log debug messages")
	version := flag.Bool("version", false, "print version and exit")
	check := flag.Bool("check", false, "check that a running engine responds on -listen and exit")
	metricsListen := flag.String("metrics-listen", "", "serve Prometheus metrics over HTTP on this host:port (loopback only unless -metrics-insecure)")
	metricsInsecure := flag.Bool("metrics-insecure", false, "allow a non-loopback -metrics-listen address")
	var options engine.Options
	flag.IntVar(&options.BufferLines, "buffer-lines", engine.DefaultBufferLines, "maximum buffered lines per detached session")
	flag.IntVar(&options.BufferBytes, "buffer-bytes", engine.DefaultBufferBytes, "maximum buffered bytes per detached session")
	flag.StringVar(&options.BufferDir, "buffer-dir", "", "save detached-session buffers in this directory so they survive an engine restart (off if empty)")
	flag.DurationVar(&options.BufferSync, "buffer-sync", time.Second, "with -buffer-dir, sync buffer files to disk this often (0 syncs every line)")
	flag.DurationVar(&options.MaxDetach, "max-detach", engine.DefaultMaxDetach, "maximum detach duration (0 keeps sessions indefinitely)")
	flag.DurationVar(&options.PingInterval, "ping-interval", engine.DefaultPingInterval, "send a PING after this long without a line from the server (0 disables the liveness check)")
	flag.DurationVar(&options.PingTimeout, "ping-timeout", engine.DefaultPingTimeout, "close the server connection if nothing arrives this long after a PING")
	flag.Func("allow-uid", "also accept socket connections from this user ID (repeatable)", func(v string) error {
		uid, err := strconv.Atoi(v)
		if err != nil || uid < 0 {
			return fmt.Errorf("invalid user ID %q", v)
		}
		options.AllowedUIDs = append(options.AllowedUIDs, uid)
		return nil
	})
	flag.Parse()
	if *version {
		fmt.Println(Version)
		return nil
	}
	if *check {
		return checkEngine(context.Background(), *listen)
	}
	if options.BufferLines < 0 || options.BufferBytes < 0 || options.MaxDetach < 0 || options.PingInterval < 0 || options.PingTimeout < 0 || options.BufferSync < 0 {
		return errors.New("buffer limits and durations must be non-negative")
	}
	if *metricsListen != "" {
		if err := checkMetricsAddr(*metricsListen, *metricsInsecure); err != nil {
			return err
		}
	}
	if options.PingInterval == 0 {
		options.PingInterval = -1 // disabled
	}
	level := slog.LevelInfo
	if *debug {
		level = slog.LevelDebug
	}
	options.Version = Version
	options.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := engine.Listen(*listen)
	if err != nil {
		return err
	}
	options.Logger.Info("engine listening", "socket", *listen)
	e := engine.New(options)
	if *metricsListen != "" {
		ml, err := net.Listen("tcp", *metricsListen)
		if err != nil {
			listener.Close()
			return fmt.Errorf("metrics listener: %v", err)
		}
		options.Logger.Info("metrics listening", "addr", ml.Addr().String())
		go serveMetrics(ctx, ml, e, options.Logger)
	}
	return e.Serve(ctx, listener)
}
