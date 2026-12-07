package bouncer

import (
	"context"
	"crypto"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
)

// upstreamTransport describes how a network's upstream connection is
// secured.
type upstreamTransport string

const (
	// TLS, certificate verified against the system roots.
	upstreamTransportTLS upstreamTransport = "tls"
	// TLS, certificate checked against a pinned fingerprint (-certfp).
	upstreamTransportPinned upstreamTransport = "pinned"
	// TLS without any certificate verification (-tls-insecure-skip-verify).
	upstreamTransportUnverified upstreamTransport = "unverified"
	// Plain-text TCP (irc+insecure://).
	upstreamTransportPlaintext upstreamTransport = "plain-text"
	// Local Unix socket.
	upstreamTransportUnix upstreamTransport = "unix"
)

// networkUpstreamTransport returns the transport security a network's
// upstream connection will use.
func networkUpstreamTransport(record *database.Network) (upstreamTransport, error) {
	u, err := record.URL()
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "ircs":
		switch {
		case record.CertFP != "":
			// Pinning takes precedence over TLSInsecureSkipVerify
			return upstreamTransportPinned, nil
		case record.TLSInsecureSkipVerify:
			return upstreamTransportUnverified, nil
		default:
			return upstreamTransportTLS, nil
		}
	case "irc+insecure":
		return upstreamTransportPlaintext, nil
	case "irc+unix", "unix":
		return upstreamTransportUnix, nil
	default:
		return "", fmt.Errorf("unknown URL scheme %q", u.Scheme)
	}
}

// insecure reports whether the transport is subject to the upstream-insecure
// policy.
func (t upstreamTransport) insecure() bool {
	return t == upstreamTransportUnverified || t == upstreamTransportPlaintext
}

// statusLabel returns a short label for "network status", or an empty string
// for the default (verified TLS) case.
func (t upstreamTransport) statusLabel() string {
	switch t {
	case upstreamTransportPinned:
		return "pinned"
	case upstreamTransportUnverified:
		return "TLS unverified"
	case upstreamTransportPlaintext:
		return "plain-text"
	default:
		return ""
	}
}

// checkUpstreamInsecurePolicy returns an error if the network uses an
// insecure upstream transport that the server policy forbids for this user.
func checkUpstreamInsecurePolicy(policy config.UpstreamInsecurePolicy, admin bool, record *database.Network) error {
	transport, err := networkUpstreamTransport(record)
	if err != nil {
		return err
	}
	if !transport.insecure() || policy.Allows(admin) {
		return nil
	}

	var what string
	switch transport {
	case upstreamTransportPlaintext:
		what = "plain-text upstream connections (irc+insecure://)"
	case upstreamTransportUnverified:
		what = "disabling upstream TLS certificate verification (-tls-insecure-skip-verify)"
	}

	var why string
	if policy == config.UpstreamInsecureAdminOnly {
		why = "only allowed for admin users"
	} else {
		why = "not allowed"
	}

	hint := ""
	if transport == upstreamTransportUnverified {
		hint = "; pin the server certificate with -certfp instead"
	}
	return fmt.Errorf("%v %v on this server (upstream-insecure %v)%v", what, why, policy, hint)
}

// checkUpstreamInsecurePolicyChange is like checkUpstreamInsecurePolicy, but
// only rejects updates that introduce a forbidden insecure transport. This
// lets users still edit (e.g. disable or rename) a network that predates a
// stricter policy; such networks are refused at connect time instead.
func checkUpstreamInsecurePolicyChange(policy config.UpstreamInsecurePolicy, admin bool, old, record *database.Network) error {
	newTransport, err := networkUpstreamTransport(record)
	if err != nil {
		return err
	}
	if oldTransport, err := networkUpstreamTransport(old); err == nil && oldTransport == newTransport {
		return nil
	}
	return checkUpstreamInsecurePolicy(policy, admin, record)
}

// upstreamTLSConfig builds the TLS client configuration used to connect to an
// ircs:// upstream.
//
// If record.CertFP is set, the server certificate is checked against the
// pinned fingerprint only (record.TLSInsecureSkipVerify is ignored).
// Otherwise, if record.TLSInsecureSkipVerify is set, the certificate is not
// verified at all. Otherwise, the usual chain and hostname verification
// applies.
func upstreamTLSConfig(record *database.Network, host string) (*tls.Config, error) {
	tlsConfig := &tls.Config{ServerName: host, NextProtos: []string{"irc"}}

	if record.SASL.Mechanism == "EXTERNAL" {
		if record.SASL.External.CertBlob == nil {
			return nil, fmt.Errorf("missing certificate for authentication")
		}
		if record.SASL.External.PrivKeyBlob == nil {
			return nil, fmt.Errorf("missing private key for authentication")
		}
		key, err := x509.ParsePKCS8PrivateKey(record.SASL.External.PrivKeyBlob)
		if err != nil {
			return nil, fmt.Errorf("failed to parse private key: %v", err)
		}
		tlsConfig.Certificates = []tls.Certificate{
			{
				Certificate: [][]byte{record.SASL.External.CertBlob},
				PrivateKey:  key.(crypto.PrivateKey),
			},
		}
	}

	if record.CertFP != "" {
		parts := strings.SplitN(record.CertFP, ":", 2)
		if len(parts) != 2 {
			return nil, fmt.Errorf("invalid certificate fingerprint %q", record.CertFP)
		}
		algo, localCertFP := parts[0], parts[1]
		switch algo {
		case "sha-256", "sha-512":
		default:
			return nil, fmt.Errorf("unsupported certificate fingerprint algorithm %q", algo)
		}

		// Chain verification is replaced by the fingerprint check below
		tlsConfig.InsecureSkipVerify = true
		tlsConfig.VerifyPeerCertificate = func(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("the server didn't present any TLS certificate")
			}

			for _, rawCert := range rawCerts {
				var remoteCertFP string
				switch algo {
				case "sha-512":
					sum := sha512.Sum512(rawCert)
					remoteCertFP = hex.EncodeToString(sum[:])
				case "sha-256":
					sum := sha256.Sum256(rawCert)
					remoteCertFP = hex.EncodeToString(sum[:])
				}

				if remoteCertFP == localCertFP {
					return nil // fingerprints match
				}
			}

			// Fingerprints don't match, let's give the user a fingerprint
			// they can use to connect
			sum := sha512.Sum512(rawCerts[0])
			remoteCertFP := hex.EncodeToString(sum[:])
			return fmt.Errorf("the configured TLS certificate fingerprint doesn't match the server's - %s", remoteCertFP)
		}
	} else if record.TLSInsecureSkipVerify {
		tlsConfig.InsecureSkipVerify = true
	}

	return tlsConfig, nil
}

// warnInsecureNetworks logs a warning for each saved network using an
// insecure upstream transport. It is meant to be called once at startup.
func (s *Server) warnInsecureNetworks(ctx context.Context, users []database.User) {
	policy := s.Config().UpstreamInsecure
	for i := range users {
		u := &users[i]
		networks, err := s.db.ListNetworks(ctx, u.ID)
		if err != nil {
			s.Logger.Warn("failed to list networks", "user", u.Username, "err", err)
			continue
		}
		for j := range networks {
			record := &networks[j]
			transport, err := networkUpstreamTransport(record)
			if err != nil || !transport.insecure() {
				continue
			}
			s.Logger.Warn("network uses an insecure upstream connection",
				"user", u.Username,
				"network", record.GetName(),
				"addr", record.Addr,
				"transport", string(transport),
				"enabled", u.Enabled && record.Enabled,
				"allowed_by_policy", policy.Allows(u.Admin),
				"policy", policy)
		}
	}
}
