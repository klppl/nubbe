package main

import "testing"

func TestIsLoopbackHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost":         true,
		"LOCALHOST":         true,
		"127.0.0.1":         true,
		"127.1.2.3":         true,
		"::1":               true,
		"[::1]":             true,
		"::1%lo0":           true,
		"::ffff:127.0.0.1":  true,
		"":                  false,
		"0.0.0.0":           false,
		"::":                false,
		"192.168.1.10":      false,
		"10.0.0.1":          false,
		"128.0.0.1":         false,
		"2001:db8::1":       false,
		"example.org":       false,
		"localhost.example": false,
		"notlocalhost":      false,
	} {
		if got := isLoopbackHost(host); got != want {
			t.Errorf("isLoopbackHost(%q) = %v, want %v", host, got, want)
		}
	}
}
