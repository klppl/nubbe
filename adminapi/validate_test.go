package adminapi

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"alice", true},
		{"a.b-c_d", true},
		{strings.Repeat("a", MaxUsernameLen), true},
		{"", false},
		{strings.Repeat("a", MaxUsernameLen+1), false},
		{"al ice", false},
		{"al\tice", false},
		{"al\x01ice", false},
		{"al/ice", false},
		{`al\ice`, false},
		{"alice@net", false},
	}
	for _, tt := range tests {
		err := ValidateUsername(tt.name)
		if tt.ok && err != nil {
			t.Errorf("ValidateUsername(%q) = %v, want nil", tt.name, err)
		}
		if !tt.ok && !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateUsername(%q) = %v, want ErrInvalid", tt.name, err)
		}
	}
}

func TestCheckPasswordParams(t *testing.T) {
	pw := func(s string) *string { return &s }
	tests := []struct {
		p  UserParams
		ok bool
	}{
		{UserParams{}, true},
		{UserParams{Password: pw("x")}, true},
		{UserParams{DisablePassword: true}, true},
		{UserParams{DisablePassword: true, Password: pw("")}, true},
		{UserParams{DisablePassword: true, Password: pw("x")}, false},
	}
	for i, tt := range tests {
		if err := CheckPasswordParams(tt.p); (err == nil) != tt.ok {
			t.Errorf("case %d: CheckPasswordParams = %v, want ok=%v", i, err, tt.ok)
		}
	}
}

func TestNetworkValidators(t *testing.T) {
	sha256 := strings.Repeat("ab", 32)
	sha512 := strings.Repeat("cd", 64)
	tests := []struct {
		desc string
		fn   func(string) (string, error)
		in   string
		want string
		ok   bool
	}{
		{"name", ValidateNetworkName, " libera ", "libera", true},
		{"name reserved", ValidateNetworkName, " * ", "", false},
		{"addr plain", ValidateNetworkAddr, " irc.libera.chat ", "irc.libera.chat", true},
		{"addr ircs", ValidateNetworkAddr, "ircs://irc.libera.chat:6697", "ircs://irc.libera.chat:6697", true},
		{"addr insecure", ValidateNetworkAddr, "irc+insecure://h", "irc+insecure://h", true},
		{"addr unix", ValidateNetworkAddr, "irc+unix:///run/irc.sock", "irc+unix:///run/irc.sock", true},
		{"addr bad scheme", ValidateNetworkAddr, "http://h", "", false},
		{"certfp empty", NormalizeCertFP, " ", "", true},
		{"certfp sha256", NormalizeCertFP, strings.ToUpper(sha256), "sha-256:" + sha256, true},
		{"certfp colons", NormalizeCertFP, "AB:" + sha256[2:], "sha-256:" + sha256, true},
		{"certfp prefixed", NormalizeCertFP, "sha-512:" + sha512, "sha-512:" + sha512, true},
		{"certfp wrong prefix", NormalizeCertFP, "sha-512:" + sha256, "", false},
		{"certfp prefix only", NormalizeCertFP, "sha-256:", "", false},
		{"certfp not hex", NormalizeCertFP, "zz", "", false},
		{"certfp bad length", NormalizeCertFP, "abcd", "", false},
	}
	for _, tt := range tests {
		got, err := tt.fn(tt.in)
		if tt.ok {
			if err != nil || got != tt.want {
				t.Errorf("%s: got %q, %v; want %q", tt.desc, got, err, tt.want)
			}
		} else if !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %q, %v; want ErrInvalid", tt.desc, got, err)
		}
	}
}

func TestResolveProxy(t *testing.T) {
	const stored = "socks5://user:secret@proxy:1080"
	got, err := ResolveProxy(stored, "socks5://user:xxxxx@proxy:1080")
	if err != nil || got != stored {
		t.Errorf("redacted echo: got %q, %v; want stored value", got, err)
	}
	got, err = ResolveProxy(stored, "socks5://proxy:1081")
	if err != nil || got != "socks5://proxy:1081" {
		t.Errorf("new proxy: got %q, %v", got, err)
	}
	got, err = ResolveProxy(stored, "")
	if err != nil || got != "" {
		t.Errorf("clear proxy: got %q, %v", got, err)
	}
	if _, err := ResolveProxy("", "ftp://proxy"); !errors.Is(err, ErrInvalid) {
		t.Errorf("bad scheme: got %v, want ErrInvalid", err)
	}
	if err := CheckProxyAddr("socks5://proxy:1080", "irc+unix:///sock"); !errors.Is(err, ErrInvalid) {
		t.Errorf("proxy with unix socket: got %v, want ErrInvalid", err)
	}
	if err := CheckProxyAddr("socks5://proxy:1080", "ircs://h"); err != nil {
		t.Errorf("proxy with tcp addr: %v", err)
	}
	if err := CheckProxyAddr("", "irc+unix:///sock"); err != nil {
		t.Errorf("no proxy with unix socket: %v", err)
	}
}
