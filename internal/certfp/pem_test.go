package certfp

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// testPEM returns a generated certificate and key as PEM; rsaPKCS1 encodes
// an RSA key as "RSA PRIVATE KEY" like older tools do.
func testPEM(t *testing.T, keyType string, rsaPKCS1 bool) (data, certDER []byte) {
	t.Helper()
	key, cert, err := Generate(keyType, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block := &pem.Block{Type: "PRIVATE KEY", Bytes: key}
	if rsaPKCS1 {
		k, err := x509.ParsePKCS8PrivateKey(key)
		if err != nil {
			t.Fatal(err)
		}
		block = &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k.(*rsa.PrivateKey))}
	}
	var buf bytes.Buffer
	pem.Encode(&buf, block) // key first: the order doesn't matter
	pem.Encode(&buf, &pem.Block{Type: "CERTIFICATE", Bytes: cert})
	return buf.Bytes(), cert
}

func TestParsePEM(t *testing.T) {
	for _, tc := range []struct {
		keyType string
		pkcs1   bool
	}{{"rsa", false}, {"rsa", true}, {"ecdsa", false}, {"ed25519", false}} {
		data, cert := testPEM(t, tc.keyType, tc.pkcs1)
		key, gotCert, err := ParsePEM(data)
		if err != nil {
			t.Fatalf("%v: %v", tc, err)
		}
		if !bytes.Equal(gotCert, cert) {
			t.Errorf("%v: certificate changed", tc)
		}
		if _, err := x509.ParsePKCS8PrivateKey(key); err != nil {
			t.Errorf("%v: key is not PKCS#8: %v", tc, err)
		}
		info, err := Info(gotCert)
		if err != nil || info.SHA512 != Fingerprints(cert).SHA512 || info.NotAfter.IsZero() || info.Subject == "" {
			t.Errorf("%v: Info = %+v, %v", tc, info, err)
		}
	}

	// A key that doesn't match the certificate.
	a, _ := testPEM(t, "ecdsa", false)
	b, _ := testPEM(t, "ecdsa", false)
	keyA := a[:bytes.Index(a, []byte("-----BEGIN CERTIFICATE"))]
	certB := b[bytes.Index(b, []byte("-----BEGIN CERTIFICATE")):]
	for name, data := range map[string][]byte{
		"mismatched key": append(append([]byte{}, keyA...), certB...),
		"no key":         certB,
		"garbage":        []byte("hello"),
	} {
		if _, _, err := ParsePEM(data); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
