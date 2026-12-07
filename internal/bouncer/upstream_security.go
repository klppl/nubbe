package bouncer

import (
	"context"
	"crypto/tls"
	"fmt"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/engineproto"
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
// upstreamTLSOptions returns the TLS settings for a network. The same
// options are sent to nubbe-engine when it dials for us.
func upstreamTLSOptions(record *database.Network, host string) (*engineproto.TLSOptions, error) {
	opts := &engineproto.TLSOptions{
		ServerName:         host,
		InsecureSkipVerify: record.TLSInsecureSkipVerify,
		CertFP:             record.CertFP,
	}
	if record.SASL.Mechanism == "EXTERNAL" {
		if record.SASL.External.CertBlob == nil {
			return nil, fmt.Errorf("missing certificate for authentication")
		}
		if record.SASL.External.PrivKeyBlob == nil {
			return nil, fmt.Errorf("missing private key for authentication")
		}
		opts.ClientCert = record.SASL.External.CertBlob
		opts.ClientKey = record.SASL.External.PrivKeyBlob
	}
	return opts, nil
}

func upstreamTLSConfig(record *database.Network, host string) (*tls.Config, error) {
	opts, err := upstreamTLSOptions(record, host)
	if err != nil {
		return nil, err
	}
	return opts.Config()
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
