// Package totp implements the SHA-1, six-digit, 30-second TOTP profile.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"time"
)

var encoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func GenerateSecret() (string, error) {
	var key [20]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return encoding.EncodeToString(key[:]), nil
}

func URI(issuer, username, secret string) string {
	path := "/" + issuer + ":" + username
	uri := url.URL{Scheme: "otpauth", Host: "totp", Path: path, RawPath: "/" + url.PathEscape(issuer) + ":" + url.PathEscape(username)}
	uri.RawQuery = url.Values{"secret": {secret}, "issuer": {issuer}}.Encode()
	return uri.String()
}

// Verify accepts a code within one 30-second step of now and returns the
// matching step, provided that step has not already been consumed.
func Verify(secret, code string, now time.Time, last int64) (int64, bool) {
	key, err := encoding.DecodeString(secret)
	if err != nil || len(key) != 20 || len(code) != 6 {
		return 0, false
	}
	step := now.Unix() / 30
	for _, counter := range []int64{step, step - 1, step + 1} {
		if counter > last && hmac.Equal([]byte(code), []byte(atCounter(key, counter))) {
			return counter, true
		}
	}
	return 0, false
}

func atCounter(key []byte, counter int64) string {
	mac := hmac.New(sha1.New, key)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(counter))
	mac.Write(msg[:])
	digest := mac.Sum(nil)
	offset := digest[len(digest)-1] & 15
	value := binary.BigEndian.Uint32(digest[offset:]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1000000)
}
