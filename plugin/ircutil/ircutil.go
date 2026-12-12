// Package ircutil contains IRC parsing and matching helpers for plugins.
package ircutil

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultChannelTypes are the channel prefixes used when CHANTYPES is absent.
const DefaultChannelTypes = "#&!+"

// Fold applies RFC 1459 casemapping to ASCII and preserves all other bytes.
func Fold(s string) string {
	var b []byte
	for i := 0; i < len(s); i++ {
		v := byte(foldRune(rune(s[i])))
		if v != s[i] {
			if b == nil {
				b = []byte(s)
			}
			b[i] = v
		}
	}
	if b == nil {
		return s
	}
	return string(b)
}

// FoldUTF8 applies RFC 1459 casemapping and replaces each malformed UTF-8 byte
// with the Unicode replacement character, as in plugins that used strings.Map.
func FoldUTF8(s string) string { return strings.Map(foldRune, s) }

func foldRune(r rune) rune {
	switch {
	case r >= 'A' && r <= 'Z':
		return r + ('a' - 'A')
	case r == '[':
		return '{'
	case r == ']':
		return '}'
	case r == '\\':
		return '|'
	case r == '~':
		return '^'
	}
	return r
}

// GlobMatch matches bytes, with * matching any sequence and ? matching one byte.
func GlobMatch(pattern, s string) bool {
	px, sx := 0, 0
	starPx, starSx := -1, 0
	for sx < len(s) {
		switch {
		case px < len(pattern) && pattern[px] == '*':
			starPx, starSx = px, sx
			px++
		case px < len(pattern) && (pattern[px] == '?' || pattern[px] == s[sx]):
			px++
			sx++
		case starPx >= 0:
			starSx++
			px, sx = starPx+1, starSx
		default:
			return false
		}
	}
	for px < len(pattern) && pattern[px] == '*' {
		px++
	}
	return px == len(pattern)
}

// ChannelTarget strips advertised STATUSMSG prefixes and checks CHANTYPES.
func ChannelTarget(target, chanTypes, statusMsg string) (string, bool) {
	if target == "" {
		return "", false
	}
	s := target
	if statusMsg != "" {
		s = strings.TrimLeft(s, statusMsg)
	}
	if s == "" {
		return "", false
	}
	if chanTypes == "" {
		chanTypes = DefaultChannelTypes
	}
	if strings.ContainsRune(chanTypes, rune(s[0])) {
		return s, true
	}
	return "", false
}

// SplitList trims and returns the non-empty lines of a setting.
func SplitList(v string) []string {
	var out []string
	for _, l := range strings.Split(v, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// ParseCTCP returns text, whether it is an ACTION, and whether it is plain text or ACTION.
func ParseCTCP(text string) (string, bool, bool) {
	if !strings.HasPrefix(text, "\x01") {
		return text, false, true
	}
	inner := strings.TrimPrefix(text, "\x01")
	inner = strings.TrimSuffix(inner, "\x01")
	if len(inner) >= 7 && strings.EqualFold(inner[:7], "ACTION ") {
		return inner[7:], true, true
	}
	if strings.EqualFold(inner, "ACTION") {
		return "", true, true
	}
	return "", false, false
}

// StripFormat removes mIRC formatting and color codes.
func StripFormat(s string) string {
	if !strings.ContainsAny(s, "\x02\x03\x0f\x16\x1d\x1e\x1f") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 0x02, 0x0f, 0x16, 0x1d, 0x1e, 0x1f:
			continue
		case 0x03:
			// Skip optional foreground (1-2 digits) and optional ,background (1-2 digits).
			j := i + 1
			for digits := 0; digits < 2 && j < len(s) && s[j] >= '0' && s[j] <= '9'; digits++ {
				j++
			}
			if j > i+1 && j < len(s) && s[j] == ',' {
				k := j + 1
				for digits := 0; digits < 2 && k < len(s) && s[k] >= '0' && s[k] <= '9'; digits++ {
					k++
				}
				if k > j+1 {
					j = k
				}
			}
			i = j - 1
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// ContainsWordFold looks for a case-insensitive match at Unicode word boundaries.
func ContainsWordFold(text, word string) bool {
	if word == "" || text == "" {
		return false
	}
	lowerText := strings.ToLower(text)
	lowerWord := strings.ToLower(word)

	offset := 0
	for offset <= len(lowerText)-len(lowerWord) {
		idx := strings.Index(lowerText[offset:], lowerWord)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(lowerWord)

		leftOK := true
		if start > 0 {
			r, _ := utf8.DecodeLastRuneInString(lowerText[:start])
			leftOK = !isWordRune(r)
		}
		rightOK := true
		if end < len(lowerText) {
			r, _ := utf8.DecodeRuneInString(lowerText[end:])
			rightOK = !isWordRune(r)
		}
		if leftOK && rightOK {
			return true
		}

		_, size := utf8.DecodeRuneInString(lowerText[start:])
		if size <= 0 {
			size = 1
		}
		offset = start + size
	}
	return false
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
