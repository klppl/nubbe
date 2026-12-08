package xirc

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/irc.v4"
)

const (
	// MaxClientLineLength bounds a line read from a client: the IRCv3 tag
	// section (8191 bytes, with the leading '@' and trailing space) plus the
	// 512-byte message body including CRLF.
	MaxClientLineLength = 8191 + 512
	// MaxServerLineLength bounds a line read from an upstream server. Servers
	// are trusted more than unauthenticated clients and some send long lines,
	// so the limit matches the engine's.
	MaxServerLineLength = 1 << 20
)

var (
	// ErrLineTooLong is returned by Reader when a line exceeds its limit.
	ErrLineTooLong = errors.New("IRC line too long")
	// ErrMissingCommand is returned by ParseMessage when a line has no
	// command, such as a line made only of tags.
	ErrMissingCommand = irc.ErrMissingCommand
)

// ParseMessage parses a line like irc.ParseMessage, but never panics. A
// trailing CRLF is ignored. Empty lines return irc.ErrZeroLengthMessage, and
// lines with tags or a prefix but no command return ErrMissingCommand.
func ParseMessage(line string) (msg *irc.Message, err error) {
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return nil, irc.ErrZeroLengthMessage
	}
	if rest, ok := strings.CutPrefix(line, "@"); ok {
		// irc.v4 indexes the remainder after the tags without checking
		// that it is non-empty.
		_, after, found := strings.Cut(rest, " ")
		if !found {
			return nil, irc.ErrMissingDataAfterTags
		}
		if after == "" {
			return nil, ErrMissingCommand
		}
	}
	defer func() {
		if r := recover(); r != nil {
			msg, err = nil, fmt.Errorf("malformed IRC message: %v", r)
		}
	}()
	return irc.ParseMessage(line)
}

// Reader reads IRC messages with a bound on the line length. Unlike
// irc.Reader, it never buffers more than the limit and never panics on
// malformed input.
type Reader struct {
	r   *bufio.Reader
	max int
}

// NewReader returns a Reader that fails with ErrLineTooLong once a line,
// including its CRLF, exceeds max bytes.
func NewReader(r io.Reader, max int) *Reader {
	return &Reader{r: bufio.NewReaderSize(r, min(max, 4096)), max: max}
}

// ReadLine returns the next raw line, including its line ending.
func (r *Reader) ReadLine() (string, error) {
	var line []byte
	for {
		part, err := r.r.ReadSlice('\n')
		if len(line)+len(part) > r.max {
			return "", ErrLineTooLong
		}
		if line == nil && err == nil {
			return string(part), nil
		}
		line = append(line, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return string(line), err
		}
	}
}

// ReadMessage returns the next message, skipping empty lines.
func (r *Reader) ReadMessage() (*irc.Message, error) {
	for {
		line, err := r.ReadLine()
		if err != nil {
			return nil, err
		}
		msg, err := ParseMessage(line)
		if errors.Is(err, irc.ErrZeroLengthMessage) {
			continue
		}
		return msg, err
	}
}
