package httpapi

import "time"

type SASLStatus struct {
	Mechanism     string `json:"mechanism"`
	PlainUsername string `json:"plain_username"`
	HasCert       bool   `json:"has_cert"`
}

type SetSASLPlainRequest struct {
	Username *string `json:"username"`
	Password *string `json:"password"`
}

type GenerateCertRequest struct {
	KeyType string `json:"key_type"`
	Bits    int    `json:"bits,omitempty"`
}

type CertFingerprints struct {
	SHA1   string `json:"sha1"`
	SHA256 string `json:"sha256"`
	SHA512 string `json:"sha512"`
}

type DeviceCertificate struct {
	ID          int64     `json:"id"`
	Label       string    `json:"label"`
	Fingerprint string    `json:"fingerprint"`
	LastUsed    time.Time `json:"last_used"`
	LastIP      string    `json:"last_ip"`
}
