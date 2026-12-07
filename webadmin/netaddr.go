package webadmin

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// Connection kinds offered by the network form. They map to the upstream
// address schemes ircs://, irc+insecure:// and irc+unix://.
const (
	connTLS   = "tls"
	connPlain = "plain"
	connUnix  = "unix"
)

const (
	defaultTLSPort   = "6697"
	defaultPlainPort = "6667"
)

// popularNetwork is a preset on the "add network" form.
type popularNetwork struct {
	ID   string
	Name string
	Host string
	Port string
	Conn string
	Note string
}

// popularNetworks are offered as one-click presets. Keep the list short and
// the addresses to the networks' official round-robin hosts.
var popularNetworks = []popularNetwork{
	{ID: "libera", Name: "Libera.Chat", Host: "irc.libera.chat", Port: defaultTLSPort, Conn: connTLS},
	{ID: "oftc", Name: "OFTC", Host: "irc.oftc.net", Port: defaultTLSPort, Conn: connTLS},
	{ID: "efnet", Name: "EFnet", Host: "irc.efnet.org", Port: defaultTLSPort, Conn: connTLS},
	{ID: "rizon", Name: "Rizon", Host: "irc.rizon.net", Port: defaultTLSPort, Conn: connTLS},
	{ID: "dalnet", Name: "DALnet", Host: "irc.dal.net", Port: defaultTLSPort, Conn: connTLS},
	{ID: "hackint", Name: "hackint", Host: "irc.hackint.org", Port: defaultTLSPort, Conn: connTLS},
	{ID: "quakenet", Name: "QuakeNet", Host: "irc.quakenet.org", Port: defaultPlainPort, Conn: connPlain, Note: "no TLS"},
}

func findPopularNetwork(id string) *popularNetwork {
	for i := range popularNetworks {
		if popularNetworks[i].ID == id {
			return &popularNetworks[i]
		}
	}
	return nil
}

// splitNetworkAddr breaks a stored upstream address into the form's fields.
// A bare host (or host:port) means TLS, like the core does.
func splitNetworkAddr(addr string) (conn, host, port string) {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return connTLS, "", ""
	}
	if !strings.Contains(addr, "://") {
		addr = "ircs://" + addr
	}
	u, err := url.Parse(addr)
	if err != nil {
		return connTLS, addr, ""
	}
	switch u.Scheme {
	case "irc+unix", "unix":
		return connUnix, u.Host + u.Path, ""
	case "irc+insecure":
		conn = connPlain
	default:
		conn = connTLS
	}
	host, port = u.Host, ""
	if h, p, err := net.SplitHostPort(u.Host); err == nil {
		host, port = h, p
	}
	return conn, host, port
}

// joinNetworkAddr builds the upstream address from the form's fields. An
// empty port means the default for the connection kind.
func joinNetworkAddr(conn, host, port string) (string, error) {
	host = strings.TrimSpace(host)
	port = strings.TrimSpace(port)
	if conn == connUnix {
		if host == "" {
			return "", fmt.Errorf("Enter the path of the Unix socket.")
		}
		if !strings.HasPrefix(host, "/") {
			return "", fmt.Errorf("The Unix socket path must be absolute, like /run/ircd/ircd.sock.")
		}
		return "irc+unix://" + host, nil
	}

	// Be forgiving: accept "ircs://host:port" or "host:port" pasted into
	// the server field.
	if strings.Contains(host, "://") {
		c, h, p := splitNetworkAddr(host)
		if c == connUnix {
			return joinNetworkAddr(c, h, "")
		}
		conn, host = c, h
		if port == "" {
			port = p
		}
	} else if h, p, err := net.SplitHostPort(host); err == nil && port == "" {
		host, port = h, p
	}
	host = strings.Trim(host, "[]")
	if host == "" {
		return "", fmt.Errorf("Enter the server's address, like irc.libera.chat.")
	}
	if strings.ContainsAny(host, " /@") {
		return "", fmt.Errorf("%q is not a valid server address. Enter only the host name, like irc.libera.chat.", host)
	}

	scheme, defPort := "ircs", defaultTLSPort
	if conn == connPlain {
		scheme, defPort = "irc+insecure", defaultPlainPort
	}
	if port == "" {
		port = defPort
	}
	if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("%q is not a valid port. Use a number such as %s.", port, defPort)
	}
	return scheme + "://" + net.JoinHostPort(host, port), nil
}
