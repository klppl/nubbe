package xirc

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"hash"
	"strconv"
	"strings"
)

// SCRAM mechanism names, as advertised in the sasl capability.
const (
	SCRAMSHA256 = "SCRAM-SHA-256"
	SCRAMSHA512 = "SCRAM-SHA-512"
)

// scramMaxIterations bounds the PBKDF2 work an IRC server can ask for.
const scramMaxIterations = 1 << 20

// IsSCRAMMechanism reports whether mech is a SCRAM mechanism NewSCRAMClient
// supports.
func IsSCRAMMechanism(mech string) bool {
	return mech == SCRAMSHA256 || mech == SCRAMSHA512
}

// SCRAMClient is a SASL SCRAM client (RFC 5802, RFC 7677) without channel
// binding. It implements the sasl.Client interface of
// github.com/emersion/go-sasl.
type SCRAMClient struct {
	mech     string
	hash     func() hash.Hash
	username string
	password string

	nonce           string
	clientFirstBare string
	serverSignature []byte
	step            int
}

// NewSCRAMClient returns a client for mech, one of SCRAMSHA256 and
// SCRAMSHA512.
func NewSCRAMClient(mech, username, password string) (*SCRAMClient, error) {
	c := &SCRAMClient{mech: mech, username: username, password: password}
	switch mech {
	case SCRAMSHA256:
		c.hash = sha256.New
	case SCRAMSHA512:
		c.hash = sha512.New
	default:
		return nil, fmt.Errorf("unsupported SCRAM mechanism %q", mech)
	}
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	c.nonce = base64.RawStdEncoding.EncodeToString(b[:])
	return c, nil
}

var scramNameEscaper = strings.NewReplacer("=", "=3D", ",", "=2C")

func (c *SCRAMClient) Start() (mech string, ir []byte, err error) {
	c.clientFirstBare = "n=" + scramNameEscaper.Replace(c.username) + ",r=" + c.nonce
	c.step = 1
	return c.mech, []byte("n,," + c.clientFirstBare), nil
}

func (c *SCRAMClient) Next(challenge []byte) ([]byte, error) {
	switch c.step {
	case 1:
		c.step = 2
		return c.clientFinal(string(challenge))
	case 2:
		c.step = 3
		return nil, c.verifyServerFinal(string(challenge))
	default:
		return nil, errors.New("SCRAM: unexpected server challenge")
	}
}

func scramAttrs(msg string) map[byte]string {
	attrs := make(map[byte]string)
	for _, part := range strings.Split(msg, ",") {
		if len(part) < 2 || part[1] != '=' {
			continue
		}
		if _, ok := attrs[part[0]]; !ok {
			attrs[part[0]] = part[2:]
		}
	}
	return attrs
}

func (c *SCRAMClient) hmac(key []byte, data string) []byte {
	h := hmac.New(c.hash, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func (c *SCRAMClient) clientFinal(serverFirst string) ([]byte, error) {
	attrs := scramAttrs(serverFirst)
	if e, ok := attrs['e']; ok {
		return nil, fmt.Errorf("SCRAM: server error: %v", e)
	}
	if _, ok := attrs['m']; ok {
		return nil, errors.New("SCRAM: unsupported mandatory extension")
	}
	nonce := attrs['r']
	if !strings.HasPrefix(nonce, c.nonce) || len(nonce) == len(c.nonce) {
		return nil, errors.New("SCRAM: invalid server nonce")
	}
	salt, err := base64.StdEncoding.DecodeString(attrs['s'])
	if err != nil || len(salt) == 0 {
		return nil, errors.New("SCRAM: invalid salt")
	}
	iter, err := strconv.Atoi(attrs['i'])
	if err != nil || iter < 1 || iter > scramMaxIterations {
		return nil, fmt.Errorf("SCRAM: invalid iteration count %q", attrs['i'])
	}

	salted, err := pbkdf2.Key(c.hash, c.password, salt, iter, c.hash().Size())
	if err != nil {
		return nil, err
	}
	clientKey := c.hmac(salted, "Client Key")
	h := c.hash()
	h.Write(clientKey)
	storedKey := h.Sum(nil)

	finalWithoutProof := "c=" + base64.StdEncoding.EncodeToString([]byte("n,,")) + ",r=" + nonce
	authMessage := c.clientFirstBare + "," + serverFirst + "," + finalWithoutProof

	proof := c.hmac(storedKey, authMessage)
	for i := range proof {
		proof[i] ^= clientKey[i]
	}
	c.serverSignature = c.hmac(c.hmac(salted, "Server Key"), authMessage)

	return []byte(finalWithoutProof + ",p=" + base64.StdEncoding.EncodeToString(proof)), nil
}

func (c *SCRAMClient) verifyServerFinal(serverFinal string) error {
	attrs := scramAttrs(serverFinal)
	if e, ok := attrs['e']; ok {
		return fmt.Errorf("SCRAM: server error: %v", e)
	}
	sig, err := base64.StdEncoding.DecodeString(attrs['v'])
	if err != nil || subtle.ConstantTimeCompare(sig, c.serverSignature) != 1 {
		return errors.New("SCRAM: invalid server signature")
	}
	return nil
}
