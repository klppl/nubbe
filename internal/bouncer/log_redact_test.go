package bouncer

import (
	"strings"
	"testing"

	"gopkg.in/irc.v4"
)

func TestRedactIRCLine(t *testing.T) {
	for _, tc := range []struct {
		line, secret string
		keep         string
	}{
		{"PASS hunter2", "hunter2", "PASS"},
		{"AUTHENTICATE Zm9vAGZvbwBiYXI=", "Zm9v", "AUTHENTICATE"},
		{"OPER admin s3cret", "s3cret", "OPER"},
		{"PRIVMSG BouncerServ :sasl set-plain bob s3cret", "s3cret", "sasl"},
		{"PRIVMSG *nubbe :plugin fish run set-key target=#c key=s3cret", "s3cret", "plugin"},
		{"PRIVMSG *Status :sasl set-plain bob s3cret", "s3cret", "sasl"},
		{"PRIVMSG nickserv :IDENTIFY bob s3cret", "s3cret", "IDENTIFY"},
		{"PRIVMSG Q@CServe.quakenet.org :AUTH bob s3cret", "s3cret", "AUTH"},
		{"PRIVMSG someone :identify me please", "please", "identify"},
	} {
		msg, err := irc.ParseMessage(tc.line)
		if err != nil {
			t.Fatal(err)
		}
		got := redactIRCLine(msg)
		if strings.Contains(got, tc.secret) || !strings.Contains(got, tc.keep) {
			t.Errorf("redactIRCLine(%q) = %q", tc.line, got)
		}
		if msg.String() == got {
			t.Errorf("message was not copied before redaction")
		}
	}

	for _, line := range []string{
		"PRIVMSG #chan :hello there",
		"PRIVMSG BouncerServ :help",
		"NICK bob",
	} {
		msg, _ := irc.ParseMessage(line)
		if got := redactIRCLine(msg); got != msg.String() {
			t.Errorf("redactIRCLine(%q) = %q, want unchanged", line, got)
		}
	}
}
