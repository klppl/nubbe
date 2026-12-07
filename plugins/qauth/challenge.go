package qauth

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"hash"
	"strings"
)

// Algorithms understood by Q's CHALLENGEAUTH, in order of preference.
// LEGACY-MD5 is deliberately unsupported (QuakeNet deprecated it).
var algorithms = []struct {
	name string
	fn   func() hash.Hash
}{
	{"HMAC-SHA-256", sha256.New},
	{"HMAC-SHA-1", sha1.New},
	{"HMAC-MD5", md5.New},
}

// pickAlgorithm returns the preferred algorithm offered by Q, or "".
func pickAlgorithm(offered []string) string {
	for _, a := range algorithms {
		for _, o := range offered {
			if strings.EqualFold(o, a.name) {
				return a.name
			}
		}
	}
	return ""
}

// challengeResponse computes the CHALLENGEAUTH response as specified at
// https://www.quakenet.org/development/challengeauth:
//
//	username = rfc1459-lowercase(username)
//	password = password truncated to 10 characters
//	key      = HEX(HASH(username + ":" + HEX(HASH(password))))
//	response = HEX(HMAC-HASH(key, challenge))
//
// It returns "" for an unsupported algorithm.
func challengeResponse(algorithm, username, password, challenge string) string {
	var fn func() hash.Hash
	for _, a := range algorithms {
		if strings.EqualFold(a.name, algorithm) {
			fn = a.fn
		}
	}
	if fn == nil {
		return ""
	}
	sum := func(s string) string {
		h := fn()
		h.Write([]byte(s))
		return hex.EncodeToString(h.Sum(nil))
	}
	key := sum(ircLower(username) + ":" + sum(truncatePassword(password)))
	mac := hmac.New(fn, []byte(key))
	mac.Write([]byte(challenge))
	return hex.EncodeToString(mac.Sum(nil))
}

// truncatePassword keeps the first 10 bytes, as Q (written in C, with
// ASCII-only passwords) only uses those.
func truncatePassword(pass string) string {
	if len(pass) > 10 {
		return pass[:10]
	}
	return pass
}

// ircLower lowercases s with RFC 1459 casemapping ([]\~ are the uppercase
// forms of {}|^), which QuakeNet (ircu) uses for account names.
func ircLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		switch {
		case c >= 'A' && c <= 'Z':
			b[i] = c + ('a' - 'A')
		case c == '[':
			b[i] = '{'
		case c == ']':
			b[i] = '}'
		case c == '\\':
			b[i] = '|'
		case c == '~':
			b[i] = '^'
		}
	}
	return string(b)
}
