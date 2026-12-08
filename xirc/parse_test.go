package xirc

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestParseMessageTagOnly(t *testing.T) {
	for _, line := range []string{
		"@a ",
		"@a \r\n",
		"@time=2026-01-01T00:00:00.000Z \r\n",
		"@a=b  ",
		"@a :pfx ",
		"   ",
		"",
		"\r\n",
	} {
		msg, err := ParseMessage(line)
		if err == nil {
			t.Errorf("ParseMessage(%q) = %v, want error", line, msg)
		}
	}
}

func TestParseMessageValid(t *testing.T) {
	msg, err := ParseMessage("@time=x :nick!u@h PRIVMSG #c :hi there\r\n")
	if err != nil {
		t.Fatal(err)
	}
	if msg.Command != "PRIVMSG" || msg.Tags["time"] != "x" || msg.Prefix.Name != "nick" ||
		len(msg.Params) != 2 || msg.Params[1] != "hi there" {
		t.Errorf("unexpected message %#v", msg)
	}
}

func TestReaderSkipsBlankAndRejectsTagOnly(t *testing.T) {
	r := NewReader(strings.NewReader("\r\n\nPING a\r\n@a \r\nPING b\r\n"), MaxClientLineLength)
	msg, err := r.ReadMessage()
	if err != nil || msg.Command != "PING" || msg.Params[0] != "a" {
		t.Fatalf("first message = %v, %v", msg, err)
	}
	if _, err := r.ReadMessage(); !errors.Is(err, ErrMissingCommand) {
		t.Fatalf("tag-only line: err = %v, want ErrMissingCommand", err)
	}
	msg, err = r.ReadMessage()
	if err != nil || msg.Params[0] != "b" {
		t.Fatalf("third message = %v, %v", msg, err)
	}
	if _, err := r.ReadMessage(); err != io.EOF {
		t.Fatalf("err = %v, want EOF", err)
	}
}

func TestReaderLineLimit(t *testing.T) {
	ok := "PRIVMSG #c :" + strings.Repeat("a", MaxClientLineLength-len("PRIVMSG #c :")-2) + "\r\n"
	r := NewReader(strings.NewReader(ok), MaxClientLineLength)
	if _, err := r.ReadMessage(); err != nil {
		t.Fatalf("line at the limit: %v", err)
	}

	// A line without a newline must fail once it passes the limit, without
	// reading the rest of the stream.
	r = NewReader(io.MultiReader(strings.NewReader(ok[:len(ok)-2]+"xx"), infinite{}), MaxClientLineLength)
	if _, err := r.ReadMessage(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("err = %v, want ErrLineTooLong", err)
	}
}

type infinite struct{}

func (infinite) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func FuzzParseMessage(f *testing.F) {
	for _, s := range []string{
		"@a ", "@a", "@a :p ", ":p ", ":p", "PING", "@a=b;c PRIVMSG #c :hi",
		":n!u@h PRIVMSG #c :x", " ", "\r\n", "@ ", "@ :",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		msg, err := ParseMessage(line)
		if err == nil && (msg == nil || msg.Command == "") {
			t.Fatalf("ParseMessage(%q) returned no command without error", line)
		}
	})
}
