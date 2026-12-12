package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"
	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/xirc"
)

const usage = `usage: nubbectl [-config path] <bouncerserv command...>
       nubbectl [-config path] [-socket path] [-o text|json] api <subcommand> [args...]
       nubbectl [-config path] [-o text|json] engine [-socket path] list|close <session> [quit...]

API subcommands:
  api status
  api users
  api user show <name>
  api user create <name> [-password-stdin] [-admin] [-enabled true|false] [-nick X] [-realname X] [-away-message X] [-away-delay D] [-away-nick X] [-buffextras true|false] [-max-networks N]
  api user update <name> [-password-stdin] [-password-prompt] [-disable-password] [-revoke-all-sessions] [-admin true|false] [-enabled true|false] [-nick X] [-realname X] [-away-message X] [-away-delay D] [-away-nick X] [-buffextras true|false] [-max-networks N]
  api user delete <name>
  api user export-config <name> [-include-secrets]
  api user import-config <name> <file|-> [-dry-run] [-include-secrets]
  api user app-passwords <name>
  api user create-app-password <name> <device-name>
  api user revoke-app-password <name> <id>
  api user reset-totp <name>
  api user history-usage <name> [-expiry duration]
  api user uploads <name>
  api user delete-upload <name> <upload-id>
  api user sessions <name>
  api user revoke-session <name> <session-id|all>
  api networks <user>
  api network show <user> <id>
  api network create <user> -addr URL [-name X] [-nick X] [-username X] [-realname X] [-pass X] [-connect-command CMD]... [-certfp FP] [-tls-insecure-skip-verify] [-proxy URL] [-auto-away] [-away-message X] [-away-delay D] [-away-nick X] [-buffextras true|false|inherit] [-enabled]
  api network update <user> <id> [-addr URL] [-name X] [-nick X] [-username X] [-realname X] [-pass X] [-connect-command CMD]... [-certfp FP] [-tls-insecure-skip-verify] [-proxy URL] [-auto-away] [-away-message X] [-away-delay D] [-away-nick X] [-buffextras true|false|inherit] [-enabled]
  api network delete <user> <id>
  api network reconnect <user> <id>
  api network perform list|add|remove|move|clear <user> <id> ...
  api sasl status <user> <id>
  api sasl set-plain <user> <id> <sasl-username> [-password-stdin]
  api sasl set-scram <user> <id> <sasl-username> [-sha512] [-password-stdin]
  api sasl reset <user> <id>
  api cert generate <user> <id> [-key-type rsa|ecdsa|ed25519] [-bits N]
  api cert fingerprint <user> <id>
  api cert status|activate|discard <user> <id>
  api cert stage <user> <id> [-key-type rsa|ecdsa|ed25519] [-bits N]
  api cert import <user> <id> [-pending] < cert-and-key.pem
  api device-cert list <user>
  api device-cert delete <user> <id>
  api channel list <user> <network-id>
  api channel show <user> <network-id> <name>
  api channel create <user> <network-id> <name> [-key K] [-detached] [-relay-detached F] [-reattach-on F] [-detach-after D] [-detach-on F]
  api channel update <user> <network-id> <name> [-key K] [-detached true|false] [-relay-detached F] [-reattach-on F] [-detach-after D] [-detach-on F]
  api channel delete <user> <network-id> <name>
  api history targets <user> <network-id>
  api history show <user> <network-id> <target> [-before RFC3339] [-limit N]
  api history search <user> <network-id> [-in target] [-from nick] [-limit N] <text...>
  api history export <user> <network-id> <target> [-format text|json] [-limit N]
  api traffic <user> [-network ID]
  api plugin list <user> [-network ID]
  api plugin enable|disable|inherit <user> <plugin> [-network ID]
  api plugin set <user> <plugin> [key=value...] [-stdin KEY] [-network ID]
  api plugin ui [<user>] <plugin> [-network ID] [-server]
  api plugin run [<user>] <plugin> <action> [key=value...] [-stdin KEY] [-network ID] [-server]
  api logs [-n 100] [-level info]
  api server info
  api server plugins
  api server plugin list|load|unload|config
  api server settings show|set|reset
  api server audit [-limit n]
  api server history-usage [-expiry duration]
  api server uploads
  api server traffic [-user <name>]
  api server broadcast <message...>
`

func init() {
	log.SetFlags(0)

	flag.Usage = func() {
		fmt.Fprint(flag.CommandLine.Output(), usage)
	}
}

func run(ctx context.Context, cfg *config.Server, words []string) error {
	var path string
	for _, listen := range cfg.Listen {
		u, err := url.Parse(listen)
		if err != nil {
			continue
		}
		if u.Scheme != "unix+admin" {
			continue
		}
		path = u.Host + u.Path
		if path == "" {
			path = config.DefaultUnixAdminPath
		}
		break
	}
	if path == "" {
		return fmt.Errorf("no listen unix+admin directive found in config")
	}
	var d net.Dialer
	uc, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		return fmt.Errorf("dial %v: %v", path, err)
	}
	defer uc.Close()
	r := xirc.NewReader(uc, xirc.MaxServerLineLength)
	if err := irc.NewWriter(uc).WriteMessage(&irc.Message{
		Command: "BOUNCERSERV",
		Params:  []string{quoteWords(words)},
	}); err != nil {
		return fmt.Errorf("write: %v", err)
	}
	for {
		m, err := r.ReadMessage()
		if err != nil {
			return fmt.Errorf("read: %v", err)
		}
		switch m.Command {
		case "PRIVMSG":
			fmt.Println(m.Trailing())
		case "BOUNCERSERV":
			if m.Param(0) == "OK" {
				return nil
			}
			fallthrough
		default:
			return errors.New(m.Trailing())
		}
	}
}

func loadConfigFile(configPath string) (*config.Server, error) {
	if configPath != "" {
		cfg, err := config.Load(configPath)
		if err != nil {
			return nil, fmt.Errorf("failed to load config file: %v", err)
		}
		return cfg, nil
	}
	return config.Defaults(), nil
}

func main() {
	var (
		configPath string
		socketPath string
		outputFmt  string
	)
	flag.StringVar(&configPath, "config", config.DefaultPath, "path to configuration file")
	flag.StringVar(&socketPath, "socket", "", "path to unix+adminapi socket (overrides config)")
	flag.StringVar(&outputFmt, "o", "text", "output format for api commands: text or json")
	flag.Parse()

	ctx := context.Background()
	args := flag.Args()
	discoverSocket := func() (string, error) {
		cfg, err := loadConfigFile(configPath)
		if err != nil {
			return "", err
		}
		return discoverAdminAPISocket(cfg)
	}
	if len(args) > 0 && args[0] == "engine" {
		opts := &engineOptions{
			output:   outputFmt,
			stdout:   os.Stdout,
			stderr:   os.Stderr,
			adminAPI: apiOptions{socket: socketPath, discoverSocket: discoverSocket},
			configSocket: func() (string, error) {
				if _, err := os.Stat(configPath); errors.Is(err, os.ErrNotExist) {
					return "", nil // use the default socket
				}
				cfg, err := loadConfigFile(configPath)
				if err != nil {
					return "", err
				}
				return cfg.UpstreamEngine, nil
			},
		}
		if err := runEngine(ctx, opts, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				os.Exit(2)
			}
			log.Fatalln(err)
		}
		return
	}
	if len(args) > 0 && args[0] == "api" {
		opts := &apiOptions{
			output: outputFmt,
			socket: socketPath,
			stdout: os.Stdout,
			stderr: os.Stderr,
			stdin:  os.Stdin,
			isTTY: func() bool {
				return term.IsTerminal(int(os.Stdin.Fd()))
			},
			readPassword: func() ([]byte, error) {
				return term.ReadPassword(int(os.Stdin.Fd()))
			},
			discoverSocket: discoverSocket,
		}
		if err := runAPI(ctx, opts, args[1:]); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return
			}
			log.Fatalln(err)
		}
		return
	}

	cfg, err := loadConfigFile(configPath)
	if err != nil {
		log.Fatalln(err)
	}
	if err := run(ctx, cfg, args); err != nil {
		log.Fatalln(err)
	}
}

func quoteWords(words []string) string {
	var s strings.Builder
	for _, word := range words {
		if s.Len() > 0 {
			s.WriteRune(' ')
		}
		s.WriteString(strconv.Quote(word))
	}
	return s.String()
}
