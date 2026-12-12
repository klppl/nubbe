package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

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
	version := flag.Bool("version", false, "print version and exit")
	check := flag.Bool("check", false, "check that a running engine responds on -listen and exit")
	configPath := flag.String("config", "", "read settings from this file, one \"flag value\" per line; re-read on SIGHUP")
	base := defaultSettings()
	defineFlags(flag.CommandLine, &base)
	flag.Parse()
	if *version {
		fmt.Println(Version)
		return nil
	}
	if err := base.validate(); err != nil {
		return err
	}
	current, err := loadSettings(base, *configPath)
	if err != nil {
		return fmt.Errorf("config: %v", err)
	}
	if *check {
		// After the config file, so a -listen set there is checked.
		return checkEngine(context.Background(), current.listen)
	}
	level := new(slog.LevelVar)
	level.Set(logLevel(current.debug))
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	// SIGHUP is handled from the start: by default it would kill the engine
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := engine.Listen(current.listen)
	if err != nil {
		return err
	}
	logger.Info("engine listening", "socket", current.listen)
	e := engine.New(current.engineOptions(logger))
	if current.metricsListen != "" {
		ml, err := net.Listen("tcp", current.metricsListen)
		if err != nil {
			listener.Close()
			return fmt.Errorf("metrics listener: %v", err)
		}
		logger.Info("metrics listening", "addr", ml.Addr().String())
		go serveMetrics(ctx, ml, e, logger)
	}
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				current = reload(e, base, current, *configPath, level, logger)
			}
		}
	}()
	return e.Serve(ctx, listener)
}
