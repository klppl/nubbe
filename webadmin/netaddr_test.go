package webadmin

import "testing"

func TestJoinNetworkAddr(t *testing.T) {
	for _, tc := range []struct {
		conn, host, port, want string
	}{
		{connTLS, "irc.libera.chat", "", "ircs://irc.libera.chat:6697"},
		{connTLS, "irc.libera.chat", "7000", "ircs://irc.libera.chat:7000"},
		{connPlain, "irc.quakenet.org", "", "irc+insecure://irc.quakenet.org:6667"},
		{connTLS, " irc.oftc.net:9999 ", "", "ircs://irc.oftc.net:9999"},
		{connTLS, "ircs://irc.oftc.net", "", "ircs://irc.oftc.net:6697"},
		{connTLS, "irc+insecure://irc.example.org:6668", "", "irc+insecure://irc.example.org:6668"},
		{connTLS, "2001:db8::1", "", "ircs://[2001:db8::1]:6697"},
		{connUnix, "/run/ircd.sock", "", "irc+unix:///run/ircd.sock"},
	} {
		got, err := joinNetworkAddr(tc.conn, tc.host, tc.port)
		if err != nil || got != tc.want {
			t.Errorf("joinNetworkAddr(%q, %q, %q) = %q, %v; want %q", tc.conn, tc.host, tc.port, got, err, tc.want)
		}
	}
	for _, tc := range [][3]string{
		{connTLS, "", ""},
		{connTLS, "irc.example.org", "http"},
		{connTLS, "irc.example.org", "70000"},
		{connTLS, "irc example org", ""},
		{connUnix, "", ""},
		{connUnix, "relative.sock", ""},
	} {
		if got, err := joinNetworkAddr(tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("joinNetworkAddr(%q, %q, %q) = %q, want error", tc[0], tc[1], tc[2], got)
		}
	}
}

func TestSplitNetworkAddr(t *testing.T) {
	for addr, want := range map[string][3]string{
		"ircs://irc.libera.chat:6697":     {connTLS, "irc.libera.chat", "6697"},
		"irc.libera.chat":                 {connTLS, "irc.libera.chat", ""},
		"irc+insecure://irc.quakenet.org": {connPlain, "irc.quakenet.org", ""},
		"irc+unix:///run/ircd.sock":       {connUnix, "/run/ircd.sock", ""},
		"unix:///run/ircd.sock":           {connUnix, "/run/ircd.sock", ""},
	} {
		c, h, p := splitNetworkAddr(addr)
		if got := [3]string{c, h, p}; got != want {
			t.Errorf("splitNetworkAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}
