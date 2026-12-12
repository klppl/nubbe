package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/adminapi/memory"
	"github.com/klppl/nubbe/internal/engine"
	"github.com/klppl/nubbe/internal/engineproto"
)

func TestEngineListClose(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "nubbe-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "engine.sock")
	listener, err := engine.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- engine.New(engine.Options{Version: "0.6.1", Logger: slog.New(slog.DiscardHandler)}).Serve(ctx, listener)
	}()
	t.Cleanup(func() { cancel(); <-done })

	ircListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ircListener.Close()
	client := &engineproto.Client{Path: path}
	stream, reply, err := client.Connect(ctx, "u1/n2", &engineproto.DialOptions{Addr: ircListener.Addr().String()})
	if err != nil {
		t.Fatal(err)
	}
	if reply.EngineVersion != "0.6.1" {
		t.Fatalf("connect version = %q", reply.EngineVersion)
	}
	server, err := ircListener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	io.WriteString(server, ":irc 001 alice :Welcome\r\n")
	stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := bufio.NewReader(stream).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	stream.Close()

	admin := memory.New(memory.Options{Version: "0.7.0", BcryptCost: 4})
	run := func(output string, args ...string) (string, error) {
		var out bytes.Buffer
		err := runEngine(ctx, &engineOptions{output: output, stdout: &out, stderr: io.Discard,
			adminAPI: apiOptions{client: admin}, configSocket: func() (string, error) { return path, nil }}, args)
		return out.String(), err
	}

	// Wait for the detach, then check the text table
	deadline := time.Now().Add(3 * time.Second)
	for {
		out, err := run("text", "list")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(out, "detached") {
			if !strings.Contains(out, "u1/n2") || !strings.Contains(out, "alice") {
				t.Fatalf("list output:\n%s", out)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session never detached:\n%s", out)
		}
		time.Sleep(time.Millisecond)
	}

	out, err := run("json", "-socket", path, "list")
	if err != nil {
		t.Fatal(err)
	}
	var list engineListOutput
	if err := json.Unmarshal([]byte(out), &list); err != nil || len(list.Sessions) != 1 || list.Sessions[0].Nick != "alice" || list.EngineVersion != "0.6.1" || list.NubbedVersion != "0.7.0" || list.VersionNote == "" {
		t.Fatalf("json list = %+v, %v\n%s", list, err, out)
	}

	// close sends QUIT with the message
	quit := make(chan string, 1)
	go func() {
		server.SetReadDeadline(time.Now().Add(3 * time.Second))
		line, _ := bufio.NewReader(server).ReadString('\n')
		server.Close()
		quit <- line
	}()
	if out, err := run("text", "close", "u1/n2", "going", "away"); err != nil || !strings.Contains(out, "closed engine session u1/n2") {
		t.Fatalf("close = %q, %v", out, err)
	}
	if line := <-quit; line != "QUIT :going away\r\n" {
		t.Fatalf("server got %q", line)
	}
	if out, err := run("text", "list"); err != nil || !strings.HasSuffix(out, "no sessions\n") || !strings.Contains(out, "nubbe-engine 0.6.1 is older than nubbed 0.7.0") {
		t.Fatalf("list after close = %q, %v", out, err)
	}
	if _, err := run("text", "close", "u1/n2"); err == nil || !engineproto.IsCode(err, engineproto.CodeNotFound) {
		t.Fatalf("closing a missing session: %v", err)
	}
	if _, err := run("text", "bogus"); err == nil {
		t.Fatal("expected an error for an unknown subcommand")
	}
}
