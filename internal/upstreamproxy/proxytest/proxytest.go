// Package proxytest is a minimal SOCKS5 server for tests.
package proxytest

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"testing"
)

// Server is a SOCKS5 server that supports CONNECT with no authentication or
// with a username and password. It does not resolve names: each requested
// host:port must be mapped with Route.
type Server struct {
	// Addr is the server's host:port.
	Addr string

	user, pass string
	ln         net.Listener

	mu       sync.Mutex
	routes   map[string]string
	requests []string
}

// New starts a server. If user is not empty, clients must authenticate with
// user and pass.
func New(t testing.TB, user, pass string) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Addr: ln.Addr().String(), user: user, pass: pass, ln: ln, routes: make(map[string]string)}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(c)
		}
	}()
	return s
}

// Route makes CONNECT requests for target (host:port as sent by the client)
// connect to addr.
func (s *Server) Route(target, addr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.routes[target] = addr
}

// Requests returns the CONNECT targets requested so far, as host:port with
// the host as the client sent it (a name is not resolved).
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *Server) serve(c net.Conn) {
	defer c.Close()
	target, err := s.handshake(c)
	if err != nil {
		return
	}
	s.mu.Lock()
	s.requests = append(s.requests, target)
	addr, ok := s.routes[target]
	s.mu.Unlock()
	if !ok {
		c.Write([]byte{5, 4, 0, 1, 0, 0, 0, 0, 0, 0}) // host unreachable
		return
	}
	up, err := net.Dial("tcp", addr)
	if err != nil {
		c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0}) // connection refused
		return
	}
	defer up.Close()
	if _, err := c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, c); up.Close(); done <- struct{}{} }()
	go func() { io.Copy(c, up); c.Close(); done <- struct{}{} }()
	<-done
	<-done
}

func (s *Server) handshake(c net.Conn) (string, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil || hdr[0] != 5 {
		return "", errors.New("bad greeting")
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return "", err
	}
	want := byte(0)
	if s.user != "" {
		want = 2
	}
	found := false
	for _, m := range methods {
		found = found || m == want
	}
	if !found {
		c.Write([]byte{5, 0xff})
		return "", errors.New("no acceptable method")
	}
	c.Write([]byte{5, want})
	if want == 2 {
		user, pass, err := readUserPass(c)
		if err != nil {
			return "", err
		}
		if user != s.user || pass != s.pass {
			c.Write([]byte{1, 1})
			return "", errors.New("bad credentials")
		}
		c.Write([]byte{1, 0})
	}

	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
		return "", errors.New("bad request")
	}
	var host string
	switch req[3] {
	case 1:
		var ip [4]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 4:
		var ip [16]byte
		if _, err := io.ReadFull(c, ip[:]); err != nil {
			return "", err
		}
		host = net.IP(ip[:]).String()
	case 3:
		var n [1]byte
		if _, err := io.ReadFull(c, n[:]); err != nil {
			return "", err
		}
		name := make([]byte, n[0])
		if _, err := io.ReadFull(c, name); err != nil {
			return "", err
		}
		host = string(name)
	default:
		return "", errors.New("bad address type")
	}
	var port [2]byte
	if _, err := io.ReadFull(c, port[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), nil
}

func readUserPass(c net.Conn) (string, string, error) {
	var b [2]byte
	if _, err := io.ReadFull(c, b[:]); err != nil || b[0] != 1 {
		return "", "", errors.New("bad auth version")
	}
	user := make([]byte, b[1])
	if _, err := io.ReadFull(c, user); err != nil {
		return "", "", err
	}
	if _, err := io.ReadFull(c, b[:1]); err != nil {
		return "", "", err
	}
	pass := make([]byte, b[0])
	if _, err := io.ReadFull(c, pass); err != nil {
		return "", "", err
	}
	return string(user), string(pass), nil
}
