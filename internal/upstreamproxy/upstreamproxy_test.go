package upstreamproxy

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/klppl/nubbe/internal/upstreamproxy/proxytest"
)

func TestParse(t *testing.T) {
	for _, tc := range []struct{ in, want, err string }{
		{"", "", ""},
		{"socks5://127.0.0.1:9050", "socks5://127.0.0.1:9050", ""},
		{" socks5h://tor:9050 ", "socks5://tor:9050", ""},
		{"socks5://proxy.example", "socks5://proxy.example:1080", ""},
		{"socks5://u:p%40ss@[::1]:1080", "socks5://u:p%40ss@[::1]:1080", ""},
		{"socks5://u@h:1", "socks5://u@h:1", ""},
		{"http://h:8080", "", "unsupported proxy scheme"},
		{"socks4://h:1080", "", "unsupported proxy scheme"},
		{"socks5://", "", "missing a host"},
		{"socks5://h:1/path", "", "must be socks5://"},
		{"socks5://h:1?x=y", "", "must be socks5://"},
		{"socks5://:secret@h:1", "", "no username"},
		{"h:1080", "", "unsupported proxy scheme"},
		{"socks5://u:sec ret%zz@h", "", "invalid proxy URL"},
	} {
		got, err := Parse(tc.in)
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("Parse(%q) error = %v, want %q", tc.in, err, tc.err)
			}
			if err != nil && strings.Contains(err.Error(), "sec ret") {
				t.Errorf("Parse(%q) error leaks the password: %v", tc.in, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("Parse(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestRedact(t *testing.T) {
	if got := Redact("socks5://u:secret@h:1"); strings.Contains(got, "secret") || !strings.Contains(got, "u:") {
		t.Errorf("Redact = %q", got)
	}
	if got := Redact("socks5://h:1"); got != "socks5://h:1" {
		t.Errorf("Redact = %q", got)
	}
	if got := Redact(""); got != "" {
		t.Errorf("Redact(\"\") = %q", got)
	}
}

func echoServer(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				line, _ := bufio.NewReader(c).ReadString('\n')
				c.Write([]byte("echo " + line))
			}()
		}
	}()
	return ln.Addr().String()
}

func TestDial(t *testing.T) {
	target := echoServer(t)
	for _, tc := range []struct{ name, user, pass, url string }{
		{"no auth", "", "", "socks5://%s"},
		{"auth", "alice", "s3cret", "socks5://alice:s3cret@%s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := proxytest.New(t, tc.user, tc.pass)
			// A name the test host can't resolve: only the proxy knows it
			srv.Route("irc.example.onion:6667", target)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			conn, err := Dial(ctx, strings.Replace(tc.url, "%s", srv.Addr, 1), nil, "irc.example.onion:6667")
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.Write([]byte("hi\n"))
			line, err := bufio.NewReader(conn).ReadString('\n')
			if err != nil || line != "echo hi\n" {
				t.Fatalf("read %q, %v", line, err)
			}
			if got := srv.Requests(); len(got) != 1 || got[0] != "irc.example.onion:6667" {
				t.Errorf("proxy requests = %v", got)
			}
		})
	}
}

func TestDialBadCredentials(t *testing.T) {
	srv := proxytest.New(t, "alice", "right")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := Dial(ctx, "socks5://alice:wrong@"+srv.Addr, nil, "irc.example.org:6697")
	if err == nil {
		t.Fatal("dial succeeded with a wrong password")
	}
	if strings.Contains(err.Error(), "wrong") {
		t.Errorf("error leaks the password: %v", err)
	}
}
