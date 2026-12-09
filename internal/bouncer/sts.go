package bouncer

import (
	"context"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/database"
)

// IRCv3 Strict Transport Security (https://ircv3.net/specs/extensions/sts).
//
// A server offers the "sts" capability with a value. Over a plain-text
// connection, "port=P" means: reconnect now over TLS on port P. Nubbe
// remembers that in memory (network.stsUpgrade) and reconnects right away.
// Over TLS, "duration=D" is the policy: for D seconds, connect to this host
// over TLS only. Nubbe stores it per network (Network.sts_*) and refreshes it
// each time the server repeats it; "duration=0" clears it. While a policy
// applies, an irc+insecure:// network connects over verified TLS to the
// policy's port instead.

// stsConnInfo describes the transport of an upstream connection, for STS.
type stsConnInfo struct {
	host     string // server host name, lower case; empty for Unix sockets
	port     int    // connected port
	secure   bool   // TLS
	upgraded bool   // TLS because of an STS policy
}

// stsValue is a parsed "sts" capability value.
type stsValue struct {
	port        int
	duration    time.Duration
	hasDuration bool
}

func parseSTSValue(v string) (stsValue, error) {
	var out stsValue
	for _, kv := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(kv, "=")
		switch strings.ToLower(k) {
		case "port":
			p, err := strconv.Atoi(val)
			if err != nil || p <= 0 || p > 65535 {
				return out, fmt.Errorf("invalid port %q", val)
			}
			out.port = p
		case "duration":
			d, err := strconv.ParseInt(val, 10, 64)
			if err != nil || d < 0 {
				return out, fmt.Errorf("invalid duration %q", val)
			}
			const maxSeconds = int64(1<<63-1) / int64(time.Second)
			if d > maxSeconds {
				d = maxSeconds
			}
			out.duration = time.Duration(d) * time.Second
			out.hasDuration = true
		}
	}
	return out, nil
}

// stsUpgradeError makes the plain-text connection close so that the network
// reconnects over TLS at once.
type stsUpgradeError struct {
	port int
}

func (e stsUpgradeError) Error() string {
	return fmt.Sprintf("server requires TLS (STS), reconnecting on port %d", e.port)
}

// stsUpgradePort returns the TLS port that a plain-text connection to host
// must use instead, or 0.
func (net *network) stsUpgradePort(ctx context.Context, host string) int {
	host = strings.ToLower(host)
	if p := net.stsUpgrade.Load(); p != nil && p.Host == host {
		return p.Port
	}
	p, err := net.user.srv.db.GetNetworkSTS(ctx, net.ID)
	if err != nil {
		net.logger.Warn("failed to load the STS policy", "err", err)
		return 0
	}
	if p.Active(host, time.Now()) {
		return p.Port
	}
	return 0
}

// handleSTS applies the server's "sts" capability, if any. It returns an
// stsUpgradeError when a plain-text connection must be replaced by TLS.
func (uc *upstreamConn) handleSTS(ctx context.Context) error {
	v, ok := uc.caps.Available["sts"]
	if !ok || uc.sts.host == "" {
		return nil
	}
	val, err := parseSTSValue(v)
	if err != nil {
		uc.logger.Warn("ignoring invalid STS policy", "value", v, "err", err)
		return nil
	}
	net := uc.network
	if !uc.sts.secure {
		if val.port == 0 {
			uc.logger.Warn("ignoring STS policy without a port on a plain-text connection", "value", v)
			return nil
		}
		net.stsUpgrade.Store(&database.STSPolicy{Host: uc.sts.host, Port: val.port})
		uc.logger.Info("server requires TLS (STS), upgrading", "port", val.port)
		return stsUpgradeError{port: val.port}
	}
	if !val.hasDuration {
		return nil
	}
	var policy *database.STSPolicy
	if val.duration > 0 {
		policy = &database.STSPolicy{
			Host:      uc.sts.host,
			Port:      uc.sts.port,
			ExpiresAt: time.Now().Add(val.duration),
		}
		uc.logger.Debug("storing STS policy", "port", uc.sts.port, "duration", val.duration)
	} else {
		net.stsUpgrade.Store(nil)
		uc.logger.Info("server cleared its STS policy")
	}
	if err := uc.srv.db.StoreNetworkSTS(ctx, net.ID, policy); err != nil {
		uc.logger.Warn("failed to store the STS policy", "err", err)
	}
	return nil
}

// newSTSConnInfo describes a TCP connection to addr (host:port).
func newSTSConnInfo(addr string, secure, upgraded bool) stsConnInfo {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return stsConnInfo{}
	}
	port, _ := strconv.Atoi(portStr)
	return stsConnInfo{host: strings.ToLower(host), port: port, secure: secure, upgraded: upgraded}
}
