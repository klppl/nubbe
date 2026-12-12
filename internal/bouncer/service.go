package bouncer

import (
	"context"
	"crypto/sha1"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io/ioutil"
	"log/slog"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/irc.v4"

	"github.com/klppl/nubbe/adminapi"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/internal/certfp"
	"github.com/klppl/nubbe/internal/upstreamproxy"
	"github.com/klppl/nubbe/xirc"
)

const serviceNick = "BouncerServ"
const serviceNickCM = "bouncerserv"
const serviceRealname = "nubbe bouncer service"

var servicePrefix = &irc.Prefix{
	Name: serviceNick,
	User: serviceNick,
	Host: serviceNick,
}

type serviceContext struct {
	context.Context
	nick    string          // optional
	network *network        // optional
	user    *user           // optional
	dc      *downstreamConn // optional
	// busy lists users whose goroutines are blocked waiting for this
	// command to complete (nested "user run" commands).
	busy  []*user
	srv   *Server
	admin bool
	print func(string)
}

type serviceCommandSet map[string]*serviceCommand

type serviceCommand struct {
	usage    string
	desc     string
	handle   func(ctx *serviceContext, params []string) error
	children serviceCommandSet
	admin    bool
	global   bool
}

// serviceTags marks BouncerServ messages as sent by a bot (IRCv3 bot mode).
// SendMessage drops the tag for clients without message-tags.
func serviceTags() irc.Tags {
	return irc.Tags{"bot": ""}
}

func sendServiceNOTICE(ctx context.Context, dc *downstreamConn, text string) {
	dc.SendMessage(ctx, &irc.Message{
		Tags:    serviceTags(),
		Prefix:  servicePrefix,
		Command: "NOTICE",
		Params:  []string{dc.nick, text},
	})
}

func sendServicePRIVMSG(ctx context.Context, dc *downstreamConn, text string) {
	sendServicePRIVMSGFrom(ctx, dc, servicePrefix, text)
}

// sendServicePRIVMSGFrom replies as prefix, the BouncerServ alias the user
// wrote to, so the reply lands in the same query window.
func sendServicePRIVMSGFrom(ctx context.Context, dc *downstreamConn, prefix *irc.Prefix, text string) {
	dc.SendMessage(ctx, &irc.Message{
		Tags:    serviceTags(),
		Prefix:  prefix,
		Command: "PRIVMSG",
		Params:  []string{dc.nick, text},
	})
}

func splitWords(s string) ([]string, error) {
	var words []string
	var lastWord strings.Builder
	escape := false
	prev := ' '
	wordDelim := ' '

	for _, r := range s {
		if escape {
			// last char was a backslash, write the byte as-is.
			lastWord.WriteRune(r)
			escape = false
		} else if r == '\\' {
			escape = true
		} else if wordDelim == ' ' && unicode.IsSpace(r) {
			// end of last word
			if !unicode.IsSpace(prev) {
				words = append(words, lastWord.String())
				lastWord.Reset()
			}
		} else if r == wordDelim {
			// wordDelim is either " or ', switch back to
			// space-delimited words.
			wordDelim = ' '
		} else if r == '"' || r == '\'' {
			if wordDelim == ' ' {
				// start of (double-)quoted word
				wordDelim = r
			} else {
				// either wordDelim is " and r is ' or vice-versa
				lastWord.WriteRune(r)
			}
		} else {
			lastWord.WriteRune(r)
		}

		prev = r
	}

	if !unicode.IsSpace(prev) {
		words = append(words, lastWord.String())
	}

	if wordDelim != ' ' {
		return nil, fmt.Errorf("unterminated quoted string")
	}
	if escape {
		return nil, fmt.Errorf("unterminated backslash sequence")
	}

	return words, nil
}

func handleServicePRIVMSG(ctx *serviceContext, text string) error {
	words, err := splitWords(text)
	if err != nil {
		return fmt.Errorf(`failed to parse command: %v`, err)
	}
	return handleServiceCommand(ctx, words)
}

func handleServiceCommand(ctx *serviceContext, words []string) error {
	words, handled, err := rewriteServiceWords(ctx, words)
	if handled {
		return err
	}
	if len(words) > 1 && ctx.user != nil && ctx.srv != nil && ctx.srv.pluginManager() != nil && ctx.pluginExists(words[0]) {
		cmd, _, ok := ctx.srv.matchPluginCommand(words)
		ownCommand := ok && len(strings.Fields(cmd.Name)) > 1
		if !ownCommand && (!ok || ctx.isPluginShortcut(words[0], words[1])) {
			return handleServicePluginFirst(ctx, words[0], words[1:])
		}
	}
	cmd, params, err := serviceCommands.Get(words)
	if err != nil {
		if ctx.srv != nil && ctx.srv.pluginManager() != nil && len(words) > 0 {
			// A plugin name alone ("fish") shows that plugin.
			if len(words) == 1 && ctx.user != nil && ctx.pluginExists(words[0]) {
				return handleServicePluginDescribe(ctx, words[0])
			}
			if handled, pluginErr := ctx.srv.handlePluginServiceCommand(ctx, words); handled {
				return pluginErr
			}
		}
		return ctx.withSuggestion(err, words)
	}
	if cmd.admin && !ctx.admin {
		if ctx.srv != nil {
			ctx.adminService().RecordAuditDenial(ctx, "admin command")
		}
		return fmt.Errorf("you must be an admin to use this command")
	}
	if !cmd.global && ctx.user == nil {
		return fmt.Errorf("this command must be run as a user (try running with user run)")
	}

	if cmd.handle == nil {
		if len(cmd.children) > 0 {
			printServiceCommandList(ctx, cmd.children, words[:len(words)-len(params)])
			return nil
		}
		// Pretend the command does not exist if it has neither children nor handler.
		// This is obviously a bug but it is better to not die anyway.
		var logger *slog.Logger
		if ctx.user != nil {
			logger = ctx.user.logger
		} else {
			logger = ctx.srv.Logger
		}
		logger.Error("command without handler and subcommands invoked", "command", words[0])
		return fmt.Errorf("command %q not found", words[0])
	}

	if err := cmd.handle(ctx, params); err == flag.ErrHelp {
		name := strings.Join(words[:len(words)-len(params)], " ")
		return fmt.Errorf(`unsupported flag (type "help %v" for a help message)`, name)
	} else {
		return err
	}
}

func (cmds serviceCommandSet) Get(params []string) (*serviceCommand, []string, error) {
	if len(params) == 0 {
		return nil, nil, fmt.Errorf("no command specified")
	}

	name := params[0]
	params = params[1:]

	cmd, ok := cmds[name]
	if !ok {
		var matches []string
		for k := range cmds {
			if strings.HasPrefix(k, name) {
				matches = append(matches, k)
				cmd = cmds[k]
			}
		}
		if len(matches) > 1 {
			sort.Strings(matches)
			return nil, params, fmt.Errorf("command %q is ambiguous: %s", name, strings.Join(matches, ", "))
		}
	}
	if cmd == nil {
		return nil, params, fmt.Errorf("command %q not found", name)
	}

	if len(params) == 0 || len(cmd.children) == 0 {
		return cmd, params, nil
	}
	return cmd.children.Get(params)
}

func (cmds serviceCommandSet) Names() []string {
	l := make([]string, 0, len(cmds))
	for name := range cmds {
		l = append(l, name)
	}
	sort.Strings(l)
	return l
}

var serviceCommands serviceCommandSet

func init() {
	serviceCommands = serviceCommandSet{
		"help": {
			usage:  "[command]",
			desc:   "print help message",
			handle: handleServiceHelp,
			global: true,
		},
		"network": {
			children: serviceCommandSet{
				"create": {
					usage:  "-addr <addr> [-name name] [-username username] [-pass pass] [-realname realname] [-certfp fingerprint] [-tls-insecure-skip-verify true|false] [-proxy url] [-nick nick] [-auto-away auto-away] [-away-message msg] [-away-delay duration] [-away-nick nick] [-buffextras true|false|inherit] [-enabled enabled] [-ignore-limit ignore-limit] [-connect-command command]...",
					desc:   "add a new network (-tls-insecure-skip-verify disables upstream TLS certificate verification, which is insecure: prefer pinning the certificate with -certfp; -proxy socks5://[user:pass@]host:port connects through a SOCKS5 proxy such as Tor)",
					handle: handleServiceNetworkCreate,
				},
				"status": {
					desc:   "show a list of saved networks and their current status",
					handle: handleServiceNetworkStatus,
				},
				"update": {
					usage:  "[name] [-addr addr] [-name name] [-username username] [-pass pass] [-realname realname] [-certfp fingerprint] [-tls-insecure-skip-verify true|false] [-proxy url] [-nick nick] [-auto-away auto-away] [-away-message msg] [-away-delay duration] [-away-nick nick] [-buffextras true|false|inherit] [-enabled enabled] [-ignore-limit ignore-limit] [-connect-command command]...",
					desc:   "update a network (-tls-insecure-skip-verify disables upstream TLS certificate verification, which is insecure: prefer pinning the certificate with -certfp; -proxy \"\" connects directly again)",
					handle: handleServiceNetworkUpdate,
				},
				"delete": {
					usage:  "[name]",
					desc:   "delete a network",
					handle: handleServiceNetworkDelete,
				},
				"quote": {
					usage:  "[name] <command>",
					desc:   "send a raw line to a network",
					handle: handleServiceNetworkQuote,
				},
				"perform": {
					children: serviceCommandSet{
						"list": {
							usage:  "[-network name]",
							desc:   "list ordered perform (connect) commands for a network (credentials redacted)",
							handle: handleServiceNetworkPerformList,
						},
						"add": {
							usage:  "[-network name] [-index N] <command>",
							desc:   "add a perform command (supports %nick%, %username%, %realname%, %network%)",
							handle: handleServiceNetworkPerformAdd,
						},
						"remove": {
							usage:  "[-network name] <N>",
							desc:   "remove the Nth perform command (1-based)",
							handle: handleServiceNetworkPerformRemove,
						},
						"move": {
							usage:  "[-network name] <from> <to>",
							desc:   "move a perform command from position <from> to <to> (1-based)",
							handle: handleServiceNetworkPerformMove,
						},
						"clear": {
							usage:  "[-network name]",
							desc:   "clear all perform commands for a network",
							handle: handleServiceNetworkPerformClear,
						},
					},
				},
			},
		},
		"certfp": {
			children: serviceCommandSet{
				"generate": {
					usage:  "[-key-type rsa|ecdsa|ed25519] [-bits N] [-network name]",
					desc:   "generate a new self-signed certificate, defaults to using RSA-3072 key",
					handle: handleServiceCertFPGenerate,
				},
				"fingerprint": {
					usage:  "[-network name]",
					desc:   "show fingerprints of certificate",
					handle: handleServiceCertFPFingerprints,
				},
				"status": {
					usage:  "[-network name]",
					desc:   "show the active and pending certificates",
					handle: handleServiceCertFPStatus,
				},
				"stage": {
					usage:  "[-key-type rsa|ecdsa|ed25519] [-bits N] [-network name]",
					desc:   "generate a pending certificate to register with NickServ before activating it",
					handle: handleServiceCertFPStage,
				},
				"activate": {
					usage:  "[-network name]",
					desc:   "use the pending certificate; the previous one stays pending for a rollback",
					handle: handleServiceCertFPActivate,
				},
				"discard": {
					usage:  "[-network name]",
					desc:   "delete the pending certificate",
					handle: handleServiceCertFPDiscard,
				},
			},
		},
		"sasl": {
			children: serviceCommandSet{
				"status": {
					usage:  "[-network name]",
					desc:   "show SASL status",
					handle: handleServiceSASLStatus,
				},
				"set-plain": {
					usage:  "[-network name] <username> <password>",
					desc:   "set SASL PLAIN credentials",
					handle: handleServiceSASLSetPlain,
				},
				"set-scram": {
					usage:  "[-network name] [-sha512] <username> <password>",
					desc:   "set SASL SCRAM-SHA-256 (or SCRAM-SHA-512) credentials",
					handle: handleServiceSASLSetSCRAM,
				},
				"reset": {
					usage:  "[-network name]",
					desc:   "disable SASL authentication and remove stored credentials",
					handle: handleServiceSASLReset,
				},
			},
		},
		"user": {
			children: serviceCommandSet{
				"sessions": {
					usage:  "[username]",
					desc:   "list active IRC and browser sessions",
					handle: handleServiceUserSessions,
					global: true,
				},
				"history-usage": {
					usage:  "[username]",
					desc:   "show history storage and the current retention preview",
					handle: handleServiceUserHistoryUsage,
					global: true,
				},
				"uploads": {
					usage:  "[username]",
					desc:   "list uploads and storage usage",
					handle: handleServiceUserUploads,
					global: true,
				},
				"delete-upload": {
					usage:  "<upload-id> [username]",
					desc:   "delete an uploaded file",
					handle: handleServiceUserDeleteUpload,
					global: true,
				},
				"revoke-session": {
					usage:  "<session-id|all> [username]",
					desc:   "revoke an active session or all sessions",
					handle: handleServiceUserRevokeSession,
					global: true,
				},
				"status": {
					usage:  "[username]",
					desc:   "show a list of users and their current status",
					handle: handleServiceUserStatus,
					admin:  true,
					global: true,
				},
				"create": {
					usage:  "-username <username> -password <password> [-disable-password] [-admin true|false] [-nick <nick>] [-realname <realname>] [-away-message <msg>] [-away-delay <duration>] [-away-nick <nick>] [-buffextras true|false] [-enabled true|false] [-max-networks <max-networks>]",
					desc:   "create a new nubbe user",
					handle: handleServiceUserCreate,
					admin:  true,
					global: true,
				},
				"update": {
					usage:  "[username] [-password <password>] [-disable-password] [-revoke-all-sessions] [-admin true|false] [-nick <nick>] [-realname <realname>] [-away-message <msg>] [-away-delay <duration>] [-away-nick <nick>] [-buffextras true|false] [-enabled true|false] [-max-networks <max-networks>]",
					desc:   "update a user",
					handle: handleServiceUserUpdate,
					global: true,
				},
				"delete": {
					usage:  "<username> [confirmation token]",
					desc:   "delete a user",
					handle: handleServiceUserDelete,
					global: true,
				},
				"run": {
					usage:  "<username> <command>",
					desc:   "run a command as another user",
					handle: handleServiceUserRun,
					admin:  true,
					global: true,
				},
			},
			global: true,
		},
		"history": {
			children: serviceCommandSet{
				"targets": {
					usage:  "[-network name]",
					desc:   "list channels and nicks with stored history, newest first",
					handle: handleServiceHistoryTargets,
				},
				"search": {
					usage:  "[-network name] [-in target] [-from nick] [-limit N] <text>",
					desc:   "search stored messages (newest -limit matches, default 20, at most 100)",
					handle: handleServiceHistorySearch,
				},
				"export": {
					usage:  "[-network name] [-format text|json] [-limit N] <target>",
					desc:   "export a target's history as a download link when uploads are enabled, or summarize it here",
					handle: handleServiceHistoryExport,
				},
			},
		},
		"channel": {
			children: serviceCommandSet{
				"status": {
					usage:  "[-network name]",
					desc:   "show a list of saved channels and their current status",
					handle: handleServiceChannelStatus,
				},
				"create": {
					usage:  "<name> [-detached true|false] [-key <key>] [-relay-detached default|none|highlight|message] [-reattach-on default|none|highlight|message] [-detach-after <duration>] [-detach-on default|none|highlight|message]",
					desc:   "create a channel",
					handle: handleServiceChannelCreate,
				},
				"update": {
					usage:  "<name> [-detached true|false] [-key <key>] [-relay-detached default|none|highlight|message] [-reattach-on default|none|highlight|message] [-detach-after <duration>] [-detach-on default|none|highlight|message]",
					desc:   "update a channel",
					handle: handleServiceChannelUpdate,
				},
				"delete": {
					usage:  "<name>",
					desc:   "delete a channel",
					handle: handleServiceChannelDelete,
				},
			},
		},
		"plugin": {
			children: serviceCommandSet{
				"list": {
					usage:  "[-network name]",
					desc:   "show the plugins loaded on this server and whether they are enabled for you (on all networks, or one network)",
					handle: handleServicePluginList,
				},
				"show": {
					usage:  "<plugin> [-network name]",
					desc:   "show a plugin's state and settings",
					handle: handleServicePluginShow,
				},
				"enable": {
					usage:  "<plugin> [-network name]",
					desc:   "enable a plugin for all your networks, or one network",
					handle: handleServicePluginEnable,
				},
				"disable": {
					usage:  "<plugin> [-network name]",
					desc:   "disable a plugin for all your networks, or one network",
					handle: handleServicePluginDisable,
				},
				"inherit": {
					usage:  "<plugin> [-network name]",
					desc:   "remove your enable/disable choice: a network inherits your choice for all networks, which inherits the plugin default",
					handle: handleServicePluginInherit,
				},
				"set": {
					usage:  "<plugin> <key> <value...> [-network name]",
					desc:   "change a plugin setting (each value is one item of a list setting); per-network settings apply to the current network unless -network is given",
					handle: handleServicePluginSet,
				},
				"reset": {
					usage:  "<plugin> <key> [-network name]",
					desc:   "reset a plugin setting to its default",
					handle: handleServicePluginReset,
				},
				"ui": {
					usage:  "<plugin> [-network name] [-server]",
					desc:   "show a plugin's panels and actions for all your networks, one network, or the whole server (admins, -server)",
					handle: handleServicePluginUI,
				},
				"run": {
					usage:  "<plugin> <action> [key=value...] [-network name] [-server] [-yes]",
					desc:   "run a plugin action (see plugin ui); actions asking for confirmation need -yes",
					handle: handleServicePluginRun,
				},
			},
		},
		"app-password": {
			children: serviceCommandSet{
				"list":   {usage: "[username]", desc: "list app passwords", handle: handleServiceAppPasswordList, global: true},
				"create": {usage: "<device-name> [username]", desc: "create an app password", handle: handleServiceAppPasswordCreate, global: true},
				"revoke": {usage: "<id> [username]", desc: "revoke an app password and disconnect its sessions", handle: handleServiceAppPasswordRevoke, global: true},
			},
		},
		"device-certificate": {
			children: serviceCommandSet{
				"status": {
					desc:   "show a list of device certificates",
					handle: handleServiceDeviceCertificateStatus,
				},
				"create": {
					usage:  "-fingerprint <fingerprint> -label <label>",
					desc:   "create a new device certificate",
					handle: handleServiceDeviceCertificateCreate,
				},
				"delete": {
					usage:  "<fingerprint>",
					desc:   "delete a device certificate",
					handle: handleServiceDeviceCertificateDelete,
				},
			},
		},
		"server": {
			children: serviceCommandSet{
				"history-usage": {
					usage:  "[duration]",
					desc:   "show history storage and preview a retention duration",
					handle: handleServiceServerHistoryUsage,
					admin:  true,
					global: true,
				},
				"uploads": {
					desc:   "show global upload storage usage",
					handle: handleServiceServerUploads,
					admin:  true,
					global: true,
				},
				"status": {
					desc:   "show server statistics",
					handle: handleServiceServerStatus,
					admin:  true,
					global: true,
				},
				"notice": {
					usage:  "<notice>",
					desc:   "broadcast a notice to all connected bouncer users",
					handle: handleServiceServerNotice,
					admin:  true,
					global: true,
				},
				"plugin": {
					children: serviceCommandSet{
						"list": {
							desc:   "list the plugins built into Nubbe, loaded or not",
							handle: handleServiceServerPluginList,
							admin:  true,
							global: true,
						},
						"show": {
							usage:  "<name>",
							desc:   "show a plugin's server options",
							handle: handleServiceServerPluginShow,
							admin:  true,
							global: true,
						},
						"load": {
							usage:  "<name> [key=value...]",
							desc:   "load a plugin for everyone, without a restart",
							handle: handleServiceServerPluginLoad,
							admin:  true,
							global: true,
						},
						"unload": {
							usage:  "<name>",
							desc:   "unload a plugin (users' settings are kept)",
							handle: handleServiceServerPluginUnload,
							admin:  true,
							global: true,
						},
						"set": {
							usage:  "<name> <key> <value...>",
							desc:   "change a server option of a loaded plugin",
							handle: handleServiceServerPluginSet,
							admin:  true,
							global: true,
						},
						"reset": {
							usage:  "<name> <key>",
							desc:   "reset a server option of a plugin to its default",
							handle: handleServiceServerPluginReset,
							admin:  true,
							global: true,
						},
					},
					admin:  true,
					global: true,
				},
				"settings": {
					desc:   "show the server title, MOTD and network limit",
					handle: handleServiceServerSettings,
					admin:  true,
					global: true,
				},
				"set": {
					usage:  "<title|motd|max-user-networks> <value...>",
					desc:   "change a server setting right away (stored in the database)",
					handle: handleServiceServerSet,
					admin:  true,
					global: true,
				},
				"reset": {
					usage:  "<title|motd|max-user-networks>",
					desc:   "go back to the config file value of a server setting",
					handle: handleServiceServerReset,
					admin:  true,
					global: true,
				},
				"debug": {
					usage:  "<on|off> [user [network]] | status",
					desc:   "enable/disable debug logging globally or for a user/network, or list enabled debug targets (will leak sensitive information)",
					handle: handleServiceServerDebug,
					admin:  true,
					global: true,
				},
			},
			admin: true,
		},
	}
}

func newFlagSet() *flag.FlagSet {
	fs := flag.NewFlagSet("", flag.ContinueOnError)
	fs.SetOutput(ioutil.Discard)
	return fs
}

type stringSliceFlag []string

func (v *stringSliceFlag) String() string {
	return fmt.Sprint([]string(*v))
}

func (v *stringSliceFlag) Set(s string) error {
	*v = append(*v, s)
	return nil
}

// stringPtrFlag is a flag value populating a string pointer. This allows to
// disambiguate between a flag that hasn't been set and a flag that has been
// set to an empty string.
type stringPtrFlag struct {
	ptr **string
}

func (f stringPtrFlag) String() string {
	if f.ptr == nil || *f.ptr == nil {
		return ""
	}
	return **f.ptr
}

func (f stringPtrFlag) Set(s string) error {
	*f.ptr = &s
	return nil
}

type boolPtrFlag struct {
	ptr **bool
}

func (f boolPtrFlag) String() string {
	if f.ptr == nil || *f.ptr == nil {
		return "<nil>"
	}
	return strconv.FormatBool(**f.ptr)
}

func (f boolPtrFlag) Set(s string) error {
	v, err := strconv.ParseBool(s)
	if err != nil {
		return err
	}
	*f.ptr = &v
	return nil
}

type intPtrFlag struct {
	ptr **int
}

func (f intPtrFlag) String() string {
	if f.ptr == nil || *f.ptr == nil {
		return "<nil>"
	}
	return strconv.Itoa(**f.ptr)
}

func (f intPtrFlag) Set(s string) error {
	v, err := strconv.Atoi(s)
	if err != nil {
		return err
	}
	*f.ptr = &v
	return nil
}

func getNetworkFromArg(ctx *serviceContext, params []string) (*network, []string, error) {
	name, params := popArg(params)
	if name == "" {
		if ctx.network == nil {
			return nil, params, fmt.Errorf("no network selected, a name argument is required")
		}
		return ctx.network, params, nil
	} else {
		network := ctx.user.getNetwork(name)
		if network == nil {
			return nil, params, fmt.Errorf("unknown network %q", name)
		}
		return network, params, nil
	}
}

type awayDelayPtrFlag struct {
	v            **int
	allowInherit bool
}

func (f awayDelayPtrFlag) String() string {
	if f.v == nil || *f.v == nil {
		return ""
	}
	return strconv.Itoa(**f.v)
}

func (f awayDelayPtrFlag) Set(s string) error {
	sec, err := adminapi.ParseAwayDelay(s, f.allowInherit)
	if err != nil {
		return err
	}
	*f.v = &sec
	return nil
}

type triStateBoolFlag struct {
	v     **bool
	clear *bool
}

func (f triStateBoolFlag) String() string {
	if f.clear != nil && *f.clear {
		return "inherit"
	}
	if f.v == nil || *f.v == nil {
		return ""
	}
	return strconv.FormatBool(**f.v)
}

func (f triStateBoolFlag) Set(s string) error {
	s = strings.TrimSpace(s)
	if s == "" || strings.EqualFold(s, "inherit") || strings.EqualFold(s, "default") {
		*f.v = nil
		*f.clear = true
		return nil
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return fmt.Errorf("invalid value %q (expected true, false or inherit)", s)
	}
	*f.v = &b
	*f.clear = false
	return nil
}

type networkFlagSet struct {
	*flag.FlagSet
	Addr, Name, Nick, Username, Pass, Realname, CertFP, Proxy *string
	AwayMessage, AwayNick                                     *string
	AwayDelay                                                 *int
	Buffextras                                                *bool
	ClearBuffextras                                           bool
	AutoAway, Enabled, TLSInsecureSkipVerify                  *bool
	IgnoreLimit                                               bool
	ConnectCommands                                           []string
}

func newNetworkFlagSet() *networkFlagSet {
	fs := &networkFlagSet{FlagSet: newFlagSet()}
	fs.Var(stringPtrFlag{&fs.Addr}, "addr", "")
	fs.Var(stringPtrFlag{&fs.Name}, "name", "")
	fs.Var(stringPtrFlag{&fs.Nick}, "nick", "")
	fs.Var(stringPtrFlag{&fs.Username}, "username", "")
	fs.Var(stringPtrFlag{&fs.Pass}, "pass", "")
	fs.Var(stringPtrFlag{&fs.Realname}, "realname", "")
	fs.Var(stringPtrFlag{&fs.CertFP}, "certfp", "")
	fs.Var(stringPtrFlag{&fs.Proxy}, "proxy", "")
	fs.Var(boolPtrFlag{&fs.AutoAway}, "auto-away", "")
	fs.Var(stringPtrFlag{&fs.AwayMessage}, "away-message", "")
	fs.Var(awayDelayPtrFlag{v: &fs.AwayDelay, allowInherit: true}, "away-delay", "")
	fs.Var(stringPtrFlag{&fs.AwayNick}, "away-nick", "")
	fs.Var(triStateBoolFlag{v: &fs.Buffextras, clear: &fs.ClearBuffextras}, "buffextras", "")
	fs.Var(boolPtrFlag{&fs.Enabled}, "enabled", "")
	fs.Var(boolPtrFlag{&fs.TLSInsecureSkipVerify}, "tls-insecure-skip-verify", "")
	fs.BoolVar(&fs.IgnoreLimit, "ignore-limit", false, "")
	fs.Var((*stringSliceFlag)(&fs.ConnectCommands), "connect-command", "")
	return fs
}

// params returns the network parameters set by the flags.
func (fs *networkFlagSet) params() adminapi.NetworkParams {
	p := adminapi.NetworkParams{
		Name:                  fs.Name,
		Addr:                  fs.Addr,
		Nick:                  fs.Nick,
		Username:              fs.Username,
		Realname:              fs.Realname,
		Pass:                  fs.Pass,
		CertFP:                fs.CertFP,
		TLSInsecureSkipVerify: fs.TLSInsecureSkipVerify,
		Proxy:                 fs.Proxy,
		AutoAway:              fs.AutoAway,
		AwayMessage:           fs.AwayMessage,
		AwayDelay:             fs.AwayDelay,
		AwayNick:              fs.AwayNick,
		Buffextras:            fs.Buffextras,
		ClearBuffextras:       fs.ClearBuffextras,
		Enabled:               fs.Enabled,
		IgnoreLimit:           fs.IgnoreLimit,
	}
	if fs.ConnectCommands != nil {
		p.ConnectCommands = &fs.ConnectCommands
	}
	return p
}

// adminService returns the shared user and network management layer, set up
// for the goroutine this command runs on.
func (ctx *serviceContext) adminService() *adminService {
	return &adminService{
		srv:    ctx.srv,
		self:   ctx.user,
		selfDC: ctx.dc,
		busy:   ctx.busy,
	}
}

// serviceError formats an error returned by the admin service. Validation
// errors are returned as-is, so that they are identical across interfaces.
func serviceError(err error, format string, args ...any) error {
	if errors.Is(err, adminapi.ErrInvalid) || errors.Is(err, adminapi.ErrForbidden) {
		return err
	}
	return fmt.Errorf(format+": %v", append(args, err)...)
}

func handleServiceNetworkCreate(ctx *serviceContext, params []string) error {
	fs := newNetworkFlagSet()
	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	if fs.Addr == nil {
		return fmt.Errorf("flag -addr is required")
	}
	if fs.IgnoreLimit && !ctx.admin {
		return fmt.Errorf("you must be an admin to use the flag -ignore-limit")
	}

	record, err := ctx.adminService().createNetwork(ctx, ctx.user.Username, fs.params())
	if err != nil {
		return serviceError(err, "could not create network")
	}

	ctx.print(fmt.Sprintf("created network %q", record.GetName()))
	return nil
}

func handleServiceNetworkStatus(ctx *serviceContext, params []string) error {
	if len(params) != 0 {
		return fmt.Errorf("expected no argument")
	}

	n := 0
	for _, network := range ctx.user.networks {
		var statuses []string
		var details string
		if uc := network.conn; uc != nil {
			if ctx.nick != "" && ctx.nick != uc.nick {
				statuses = append(statuses, "connected as "+uc.nick)
			} else {
				statuses = append(statuses, "connected")
			}
			details = fmt.Sprintf("%v channels", uc.channels.Len())
			if network.lastConnect != nil && network.lastConnect.Engine {
				details += "; " + network.lastConnect.Summary()
			}
		} else if !network.Enabled {
			statuses = append(statuses, "disabled")
		} else {
			statuses = append(statuses, "disconnected")
			if network.lastError != nil {
				details = network.lastError.Error()
			}
		}

		if network == ctx.network {
			statuses = append(statuses, "current")
		}
		if uc := network.conn; uc != nil && uc.sts.upgraded {
			statuses = append(statuses, "TLS via STS")
		} else if transport, err := networkUpstreamTransport(&network.Network); err == nil {
			if label := transport.statusLabel(); label != "" {
				statuses = append(statuses, label)
			}
		}
		if network.Proxy != "" {
			statuses = append(statuses, "via proxy "+upstreamproxy.Host(network.Proxy))
		}

		name := network.GetName()
		if name != network.Addr {
			name = fmt.Sprintf("%v (%v)", name, network.Addr)
		}

		s := fmt.Sprintf("%v [%v]", name, strings.Join(statuses, ", "))
		if details != "" {
			s += ": " + details
		}
		ctx.print(s)

		n++
	}

	if n == 0 {
		ctx.print(`No network configured, add one with "network create".`)
	}

	return nil
}

func handleServiceNetworkUpdate(ctx *serviceContext, params []string) error {
	network, params, err := getNetworkFromArg(ctx, params)
	if err != nil {
		return err
	}

	fs := newNetworkFlagSet()
	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	if fs.IgnoreLimit && !ctx.admin {
		return fmt.Errorf("you must be an admin to use the flag -ignore-limit")
	}

	record, err := ctx.adminService().updateNetwork(ctx, ctx.user.Username, network.ID, fs.params())
	if err != nil {
		return serviceError(err, "could not update network")
	}

	ctx.print(fmt.Sprintf("updated network %q", record.GetName()))
	return nil
}

func handleServiceNetworkDelete(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument")
	}
	network, params, err := getNetworkFromArg(ctx, params)
	if err != nil {
		return err
	}

	if err := ctx.adminService().DeleteNetwork(ctx, ctx.user.Username, network.ID); err != nil {
		return err
	}

	ctx.print(fmt.Sprintf("deleted network %q", network.GetName()))
	return nil
}

func handleServiceNetworkQuote(ctx *serviceContext, params []string) error {
	if len(params) != 1 && len(params) != 2 {
		return fmt.Errorf("expected one or two arguments")
	}

	raw := params[len(params)-1]
	params = params[:len(params)-1]

	network, params, err := getNetworkFromArg(ctx, params)
	if err != nil {
		return err
	}

	uc := network.conn
	if uc == nil {
		return fmt.Errorf("network %q is not currently connected", network.GetName())
	}

	m, err := xirc.ParseMessage(raw)
	if err != nil {
		return fmt.Errorf("failed to parse command %q: %v", raw, err)
	}
	uc.SendMessage(ctx, m)

	ctx.print(fmt.Sprintf("sent command to %q", network.GetName()))
	return nil
}

func printPerformList(ctx *serviceContext, netName string, redacted []string) {
	if len(redacted) == 0 {
		ctx.print(fmt.Sprintf("no perform commands configured for %q", netName))
		return
	}
	ctx.print(fmt.Sprintf("perform commands for %q (%d):", netName, len(redacted)))
	for i, cmd := range redacted {
		ctx.print(fmt.Sprintf("  %d. %s", i+1, cmd))
	}
}

func handleServiceNetworkPerformList(ctx *serviceContext, params []string) error {
	network, err := newSelectNetworkFlagSet().parseNetwork(ctx, params, 0)
	if err != nil {
		return err
	}
	printPerformList(ctx, network.GetName(), xirc.RedactLines(network.ConnectCommands))
	return nil
}

func handleServiceNetworkPerformAdd(ctx *serviceContext, params []string) error {
	var index int
	fs := newSelectNetworkFlagSet()
	fs.IntVar(&index, "index", 0, "")
	if err := fs.parse(params, anyArgs); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("usage: network perform add [-network name] [-index N] <command>")
	}
	network, err := fs.selectedNetwork(ctx)
	if err != nil {
		return err
	}
	cmd := strings.Join(fs.Args(), " ")
	edit := adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandAdd,
		Command: cmd,
	}
	if index != 0 {
		if index < 1 {
			return fmt.Errorf("index must be >= 1")
		}
		zero := index - 1
		edit.Index = &zero
	}
	redacted, err := ctx.adminService().EditConnectCommands(ctx, ctx.user.Username, network.ID, edit)
	if err != nil {
		return serviceError(err, "could not add perform command")
	}
	printPerformList(ctx, network.GetName(), redacted)
	return nil
}

func handleServiceNetworkPerformRemove(ctx *serviceContext, params []string) error {
	fs := newSelectNetworkFlagSet()
	if err := fs.parse(params, anyArgs); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: network perform remove [-network name] <N>")
	}
	n, err := strconv.Atoi(fs.Arg(0))
	if err != nil || n < 1 {
		return fmt.Errorf("invalid index %q (expected 1-based number)", fs.Arg(0))
	}
	network, err := fs.selectedNetwork(ctx)
	if err != nil {
		return err
	}
	zero := n - 1
	redacted, err := ctx.adminService().EditConnectCommands(ctx, ctx.user.Username, network.ID, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandRemove,
		Index:  &zero,
	})
	if err != nil {
		return serviceError(err, "could not remove perform command")
	}
	printPerformList(ctx, network.GetName(), redacted)
	return nil
}

func handleServiceNetworkPerformMove(ctx *serviceContext, params []string) error {
	fs := newSelectNetworkFlagSet()
	if err := fs.parse(params, anyArgs); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: network perform move [-network name] <from> <to>")
	}
	from, err := strconv.Atoi(fs.Arg(0))
	if err != nil || from < 1 {
		return fmt.Errorf("invalid source index %q (expected 1-based number)", fs.Arg(0))
	}
	to, err := strconv.Atoi(fs.Arg(1))
	if err != nil || to < 1 {
		return fmt.Errorf("invalid destination index %q (expected 1-based number)", fs.Arg(1))
	}
	network, err := fs.selectedNetwork(ctx)
	if err != nil {
		return err
	}
	zeroFrom := from - 1
	redacted, err := ctx.adminService().EditConnectCommands(ctx, ctx.user.Username, network.ID, adminapi.ConnectCommandEdit{
		Action:  adminapi.ConnectCommandMove,
		Index:   &zeroFrom,
		ToIndex: to - 1,
	})
	if err != nil {
		return serviceError(err, "could not move perform command")
	}
	printPerformList(ctx, network.GetName(), redacted)
	return nil
}

func handleServiceNetworkPerformClear(ctx *serviceContext, params []string) error {
	network, err := newSelectNetworkFlagSet().parseNetwork(ctx, params, 0)
	if err != nil {
		return err
	}
	if _, err := ctx.adminService().EditConnectCommands(ctx, ctx.user.Username, network.ID, adminapi.ConnectCommandEdit{
		Action: adminapi.ConnectCommandClear,
	}); err != nil {
		return serviceError(err, "could not clear perform commands")
	}
	ctx.print(fmt.Sprintf("cleared perform commands for %q", network.GetName()))
	return nil
}

func sendCertfpFingerprints(ctx *serviceContext, fp *adminapi.CertFingerprints) {
	ctx.print("SHA-1 fingerprint: " + fp.SHA1)
	ctx.print("SHA-256 fingerprint: " + fp.SHA256)
	ctx.print("SHA-512 fingerprint: " + fp.SHA512)
}

// selectNetworkFlagSet is the flag set of a BouncerServ command that acts on one
// network: the one named with -network, or else the client's network.
type selectNetworkFlagSet struct {
	*flag.FlagSet
	networkName *string
}

func newSelectNetworkFlagSet() *selectNetworkFlagSet {
	fs := newFlagSet()
	return &selectNetworkFlagSet{
		FlagSet:     fs,
		networkName: fs.String("network", "", "select a network"),
	}
}

// anyArgs makes selectNetworkFlagSet.parse accept any number of arguments.
const anyArgs = -1

// parse parses params and checks that exactly nargs positional arguments
// remain (any number with anyArgs). names, if given, describe the
// arguments in the error message.
func (fs *selectNetworkFlagSet) parse(params []string, nargs int, names ...string) error {
	if err := fs.Parse(params); err != nil {
		return err
	}
	if nargs != anyArgs {
		return checkArgCount(fs.Args(), nargs, names...)
	}
	return nil
}

// selectedNetwork returns the selected network.
func (fs *selectNetworkFlagSet) selectedNetwork(ctx *serviceContext) (*network, error) {
	return getNetworkFromFlag(ctx, *fs.networkName)
}

// parseNetwork is parse followed by selectedNetwork.
func (fs *selectNetworkFlagSet) parseNetwork(ctx *serviceContext, params []string, nargs int, names ...string) (*network, error) {
	if err := fs.parse(params, nargs, names...); err != nil {
		return nil, err
	}
	return fs.selectedNetwork(ctx)
}

var numberWords = []string{"no", "one", "two", "three", "four"}

// checkArgCount checks that args holds exactly n arguments, with the
// wording BouncerServ uses for argument-count errors.
func checkArgCount(args []string, n int, names ...string) error {
	if len(args) == n {
		return nil
	}
	if n == 0 {
		return fmt.Errorf("unexpected argument: %v", args[0])
	}
	count := fmt.Sprint(n)
	if n < len(numberWords) {
		count = numberWords[n]
	}
	msg := "expected exactly " + count + " argument"
	if n != 1 {
		msg += "s"
	}
	if len(names) > 0 {
		msg += ": " + joinWords(names)
	}
	return errors.New(msg)
}

// joinWords joins "a", "b" and "c" as "a, b and c".
func joinWords(l []string) string {
	if len(l) == 1 {
		return l[0]
	}
	return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
}

func getNetworkFromFlag(ctx *serviceContext, name string) (*network, error) {
	if name == "" {
		if ctx.network == nil {
			return nil, fmt.Errorf("no network selected, -network is required")
		}
		return ctx.network, nil
	} else {
		network := ctx.user.getNetwork(name)
		if network == nil {
			return nil, fmt.Errorf("unknown network %q", name)
		}
		return network, nil
	}
}

func handleServiceCertFPGenerate(ctx *serviceContext, params []string) error {
	fs := newSelectNetworkFlagSet()
	keyType := fs.String("key-type", "rsa", "key type to generate (rsa, ecdsa, ed25519)")
	bits := fs.Int("bits", 3072, "size of key to generate, meaningful only for RSA")
	if err := fs.parse(params, 0); err != nil {
		return err
	}
	if *bits <= 0 || *bits > certfp.MaxRSABits {
		return fmt.Errorf("invalid value for -bits")
	}

	network, err := fs.selectedNetwork(ctx)
	if err != nil {
		return err
	}

	fingerprints, err := ctx.adminService().GenerateNetworkCert(ctx, ctx.user.Username, network.ID, *keyType, *bits)
	if err != nil {
		return err
	}
	ctx.print("certificate generated")
	sendCertfpFingerprints(ctx, fingerprints)
	return nil
}

func handleServiceCertFPFingerprints(ctx *serviceContext, params []string) error {
	network, err := newSelectNetworkFlagSet().parseNetwork(ctx, params, 0)
	if err != nil {
		return err
	}

	fingerprints, err := ctx.adminService().NetworkCertFingerprints(ctx, ctx.user.Username, network.ID)
	if errors.Is(err, adminapi.ErrNotFound) {
		return fmt.Errorf("CertFP not set up")
	}
	if err != nil {
		return err
	}
	sendCertfpFingerprints(ctx, fingerprints)
	return nil
}

func handleServiceSASLStatus(ctx *serviceContext, params []string) error {
	network, err := newSelectNetworkFlagSet().parseNetwork(ctx, params, 0)
	if err != nil {
		return err
	}

	status, err := ctx.adminService().GetNetworkSASL(ctx, ctx.user.Username, network.ID)
	if err != nil {
		return err
	}
	switch status.Mechanism {
	case "PLAIN", "SCRAM-SHA-256", "SCRAM-SHA-512":
		ctx.print(fmt.Sprintf("SASL %v enabled with username %q", status.Mechanism, status.PlainUsername))
	case "EXTERNAL":
		ctx.print("SASL EXTERNAL (CertFP) enabled")
	case "":
		ctx.print("SASL is disabled")
	}

	if uc := network.conn; uc != nil {
		if uc.account != "" {
			ctx.print(fmt.Sprintf("Authenticated on upstream network with account %q", uc.account))
		} else {
			ctx.print("Unauthenticated on upstream network")
		}
	} else {
		ctx.print("Disconnected from upstream network")
	}

	return nil
}

func handleServiceSASLSetPlain(ctx *serviceContext, params []string) error {
	fs := newSelectNetworkFlagSet()
	network, err := fs.parseNetwork(ctx, params, 2, "the username", "the password")
	if err != nil {
		return err
	}

	if err := ctx.adminService().SetNetworkSASLPlain(ctx, ctx.user.Username, network.ID, fs.Arg(0), fs.Arg(1)); err != nil {
		return err
	}

	ctx.print("credentials saved")
	return nil
}

func handleServiceSASLSetSCRAM(ctx *serviceContext, params []string) error {
	fs := newSelectNetworkFlagSet()
	sha512 := fs.Bool("sha512", false, "use SCRAM-SHA-512 instead of SCRAM-SHA-256")
	network, err := fs.parseNetwork(ctx, params, 2, "the username", "the password")
	if err != nil {
		return err
	}

	mechanism := xirc.SCRAMSHA256
	if *sha512 {
		mechanism = xirc.SCRAMSHA512
	}
	if err := ctx.adminService().SetNetworkSASLPassword(ctx, ctx.user.Username, network.ID, mechanism, fs.Arg(0), fs.Arg(1)); err != nil {
		return err
	}

	ctx.print(fmt.Sprintf("%v credentials saved", mechanism))
	return nil
}

func handleServiceSASLReset(ctx *serviceContext, params []string) error {
	network, err := newSelectNetworkFlagSet().parseNetwork(ctx, params, 0)
	if err != nil {
		return err
	}

	if err := ctx.adminService().ResetNetworkSASL(ctx, ctx.user.Username, network.ID); err != nil {
		return err
	}

	ctx.print("credentials reset")
	return nil
}

// serviceUserError formats an error returned by the admin service for an
// operation on username.
func serviceUserError(err error, username string) error {
	if errors.Is(err, adminapi.ErrNotFound) {
		return fmt.Errorf("unknown username %q", username)
	}
	return err
}

func handleServiceUserStatus(ctx *serviceContext, params []string) error {
	if len(params) > 1 {
		return fmt.Errorf("expected zero or one argument")
	}

	svc := ctx.adminService()

	// Limit to a small amount of users to avoid sending
	// thousands of messages on large instances.
	const maxUsers = 50
	var users []database.User
	var n int

	if len(params) == 0 {
		var err error
		users, err = ctx.srv.db.ListUsers(ctx)
		if err != nil {
			return fmt.Errorf("could not list users: %v", err)
		}
		sort.Slice(users, func(i, j int) bool {
			return users[i].Username < users[j].Username
		})
		n = len(users)
		if len(users) > maxUsers {
			users = users[:maxUsers]
		}
	} else {
		username := params[0]
		record, err := svc.getUserRecord(ctx, username)
		if err != nil {
			return serviceUserError(err, username)
		}
		users = append(users, *record)
		n = 1
	}

	for i := range users {
		st, err := svc.userStatus(ctx, &users[i])
		if err != nil {
			return fmt.Errorf("could not get status of user %q: %v", users[i].Username, err)
		}

		var attrs []string
		if st.Admin {
			attrs = append(attrs, "admin")
		}
		if !st.Enabled {
			attrs = append(attrs, "disabled")
		}

		line := st.Username
		if len(attrs) > 0 {
			line += " (" + strings.Join(attrs, ", ") + ")"
		}
		line += fmt.Sprintf(": %d networks", len(st.Networks))
		if st.MaxNetworks >= 0 {
			line += fmt.Sprintf(" (%d max)", st.MaxNetworks)
		}
		ctx.print(line)
	}
	if n > len(users) {
		ctx.print(fmt.Sprintf("(%d more users omitted)", n-len(users)))
	}

	return nil
}

func handleServiceUserCreate(ctx *serviceContext, params []string) error {
	fs := newFlagSet()
	username := fs.String("username", "", "")
	password := fs.String("password", "", "")
	disablePassword := fs.Bool("disable-password", false, "")
	nick := fs.String("nick", "", "")
	realname := fs.String("realname", "", "")
	awayMessage := fs.String("away-message", "", "")
	var awayDelay *int
	fs.Var(awayDelayPtrFlag{v: &awayDelay}, "away-delay", "")
	awayNick := fs.String("away-nick", "", "")
	buffextras := fs.Bool("buffextras", false, "")
	admin := fs.Bool("admin", false, "")
	enabled := fs.Bool("enabled", true, "")
	maxNetworks := fs.Int("max-networks", -1, "")

	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	if *username == "" {
		return fmt.Errorf("flag -username is required")
	}
	if *password != "" && *disablePassword {
		return fmt.Errorf("flags -password and -disable-password are mutually exclusive")
	}
	if *password == "" && !*disablePassword {
		return fmt.Errorf("flag -password is required")
	}

	p := adminapi.UserParams{
		DisablePassword: *disablePassword,
		Admin:           admin,
		Enabled:         enabled,
		Nick:            nick,
		Realname:        realname,
		MaxNetworks:     maxNetworks,
		AwayMessage:     awayMessage,
		AwayDelay:       awayDelay,
		AwayNick:        awayNick,
		Buffextras:      buffextras,
	}
	if !*disablePassword {
		p.Password = password
	}
	if _, err := ctx.adminService().CreateUser(ctx, *username, p); err != nil {
		return serviceError(err, "could not create user")
	}

	ctx.print(fmt.Sprintf("created user %q", *username))
	return nil
}

func popArg(params []string) (string, []string) {
	if len(params) > 0 && !strings.HasPrefix(params[0], "-") {
		return params[0], params[1:]
	}
	return "", params
}

func handleServiceUserUpdate(ctx *serviceContext, params []string) error {
	var password, nick, realname, awayMessage, awayNick *string
	var admin, enabled, buffextras *bool
	var disablePassword, revokeAllSessions bool
	var maxNetworks, awayDelay *int
	fs := newFlagSet()
	fs.Var(stringPtrFlag{&password}, "password", "")
	fs.BoolVar(&disablePassword, "disable-password", false, "")
	fs.BoolVar(&revokeAllSessions, "revoke-all-sessions", false, "")
	fs.Var(stringPtrFlag{&nick}, "nick", "")
	fs.Var(stringPtrFlag{&realname}, "realname", "")
	fs.Var(stringPtrFlag{&awayMessage}, "away-message", "")
	fs.Var(awayDelayPtrFlag{v: &awayDelay}, "away-delay", "")
	fs.Var(stringPtrFlag{&awayNick}, "away-nick", "")
	fs.Var(boolPtrFlag{&buffextras}, "buffextras", "")
	fs.Var(boolPtrFlag{&admin}, "admin", "")
	fs.Var(boolPtrFlag{&enabled}, "enabled", "")
	fs.Var(intPtrFlag{&maxNetworks}, "max-networks", "")

	username, params := popArg(params)
	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	if username == "" && ctx.user == nil {
		return fmt.Errorf("cannot determine the user to update")
	}

	if password != nil && disablePassword {
		return fmt.Errorf("flags -password and -disable-password are mutually exclusive")
	}

	if username != "" && (ctx.user == nil || username != ctx.user.Username) {
		if !ctx.admin {
			return fmt.Errorf("you must be an admin to update other users")
		}
	} else {
		username = ctx.user.Username
		if admin != nil {
			return fmt.Errorf("cannot update -admin of own user")
		}
		if enabled != nil {
			return fmt.Errorf("cannot update -enabled of own user")
		}
		if maxNetworks != nil && !ctx.admin {
			return fmt.Errorf("cannot update -max-networks of own user")
		}
	}

	err := ctx.adminService().UpdateUser(ctx, username, adminapi.UserParams{
		Password:          password,
		DisablePassword:   disablePassword,
		RevokeAllSessions: revokeAllSessions,
		Admin:             admin,
		Enabled:           enabled,
		Nick:              nick,
		Realname:          realname,
		MaxNetworks:       maxNetworks,
		AwayMessage:       awayMessage,
		AwayDelay:         awayDelay,
		AwayNick:          awayNick,
		Buffextras:        buffextras,
	})
	if err != nil {
		return serviceUserError(err, username)
	}

	ctx.print(fmt.Sprintf("updated user %q", username))
	return nil
}

func handleServiceUserDelete(ctx *serviceContext, params []string) error {
	if len(params) != 1 && len(params) != 2 {
		return fmt.Errorf("expected one or two arguments")
	}

	username := params[0]
	hashBytes := sha1.Sum([]byte(username))
	hash := fmt.Sprintf("%x", hashBytes[0:3])

	self := ctx.user != nil && ctx.user.Username == username

	if !ctx.admin && !self {
		return fmt.Errorf("only admins may delete other users")
	}

	svc := ctx.adminService()
	if _, err := svc.getUserRecord(ctx, username); err != nil {
		return serviceUserError(err, username)
	}

	if len(params) < 2 {
		ctx.print(fmt.Sprintf(`To confirm user deletion, send "user delete %s %s"`, username, hash))
		return nil
	}

	if token := params[1]; token != hash {
		return fmt.Errorf("provided confirmation token doesn't match user")
	}

	// Deleting ourselves completes once this command returns
	if err := svc.DeleteUser(ctx, username); err != nil {
		return serviceUserError(err, username)
	}

	if self {
		ctx.print(fmt.Sprintf("Goodbye %s, deleting your account. There will be no further confirmation.", username))
	} else {
		ctx.print(fmt.Sprintf("deleted user %q", username))
	}

	return nil
}

type userRunMsg struct {
	message string
	err     error
}

func handleServiceUserRun(ctx *serviceContext, params []string) error {
	if len(params) < 2 {
		return fmt.Errorf("expected at least two arguments")
	}

	username := params[0]
	params = params[1:]
	if ctx.user != nil && username == ctx.user.Username {
		return handleServiceCommand(ctx, params)
	}

	u := ctx.srv.getUser(username)
	if u == nil {
		return fmt.Errorf("unknown username %q", username)
	}
	if slices.Contains(ctx.busy, u) {
		return fmt.Errorf("cannot run a command as %q: it is waiting for this command to complete", username)
	}

	// While u runs the command, our own goroutine is blocked
	busy := ctx.busy
	if ctx.user != nil {
		busy = append(slices.Clip(busy), ctx.user)
	}

	msgCh := make(chan userRunMsg, 1)
	ev := eventUserRun{
		auditActor: adminapi.AuditActorFromContext(ctx),
		params:     params,
		ch:         msgCh,
		busy:       busy,
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-u.done:
		return fmt.Errorf("user %q is not running", u.Username)
	case u.events <- ev:
	}
	for {
		select {
		case <-ctx.Done():
			// This handles a possible race condition:
			// - we send ev to u.events
			// - the user goroutine for u stops (because of a crash or user deletion)
			// - we would block on printCh
			// Quitting on ctx.Done() prevents us from blocking indefinitely
			// in case the event is never processed.
			// TODO: Properly fix this condition by flushing the u.events queue
			//       and running close(ev.print) in a defer
			return fmt.Errorf("timeout executing command")
		case msg := <-msgCh:
			if msg.message != "" {
				ctx.print(msg.message)
			} else {
				return msg.err
			}
		}
	}
}

func handleServiceChannelStatus(ctx *serviceContext, params []string) error {
	var defaultNetworkName string
	if ctx.network != nil {
		defaultNetworkName = ctx.network.GetName()
	}

	fs := newFlagSet()
	networkName := fs.String("network", defaultNetworkName, "")

	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}

	n := 0
	svc := ctx.adminService()

	sendNetwork := func(network *network) error {
		channels, err := svc.ListChannels(ctx, ctx.user.Username, network.ID)
		if err != nil {
			return channelServiceError(err, "failed to list channels")
		}

		for _, ch := range channels {
			name := ch.Name
			if *networkName == "" {
				name += "/" + network.GetName()
			}

			var status string
			if ch.Joined {
				status = "joined"
			} else if network.conn != nil {
				status = "parted"
			} else {
				status = "disconnected"
			}

			if ch.Detached {
				status += ", detached"
			}

			s := fmt.Sprintf("%v [%v]", name, status)
			ctx.print(s)

			n++
		}
		return nil
	}

	if *networkName == "" {
		for _, network := range ctx.user.networks {
			if err := sendNetwork(network); err != nil {
				return err
			}
		}
	} else {
		network := ctx.user.getNetwork(*networkName)
		if network == nil {
			return fmt.Errorf("unknown network %q", *networkName)
		}
		if err := sendNetwork(network); err != nil {
			return err
		}
	}

	if n == 0 {
		ctx.print("No channel configured.")
	}

	return nil
}

func parseFilter(filter string) (database.MessageFilter, error) {
	switch filter {
	case "default":
		return database.FilterDefault, nil
	case "none":
		return database.FilterNone, nil
	case "highlight":
		return database.FilterHighlight, nil
	case "message":
		return database.FilterMessage, nil
	}
	return 0, fmt.Errorf("unknown filter: %q", filter)
}

type channelFlagSet struct {
	*flag.FlagSet
	Detached                                              *bool
	Key, RelayDetached, ReattachOn, DetachAfter, DetachOn *string
}

func newChannelFlagSet() *channelFlagSet {
	fs := &channelFlagSet{FlagSet: newFlagSet()}
	fs.Var(boolPtrFlag{&fs.Detached}, "detached", "")
	fs.Var(stringPtrFlag{&fs.Key}, "key", "")
	fs.Var(stringPtrFlag{&fs.RelayDetached}, "relay-detached", "")
	fs.Var(stringPtrFlag{&fs.ReattachOn}, "reattach-on", "")
	fs.Var(stringPtrFlag{&fs.DetachAfter}, "detach-after", "")
	fs.Var(stringPtrFlag{&fs.DetachOn}, "detach-on", "")
	return fs
}

// params converts the flags to admin service parameters.
func (fs *channelFlagSet) params() (adminapi.ChannelParams, error) {
	p := adminapi.ChannelParams{
		Detached:      fs.Detached,
		Key:           fs.Key,
		RelayDetached: fs.RelayDetached,
		ReattachOn:    fs.ReattachOn,
		DetachOn:      fs.DetachOn,
	}
	if fs.DetachAfter != nil {
		dur, err := time.ParseDuration(*fs.DetachAfter)
		if err != nil || dur < 0 {
			return p, fmt.Errorf("unknown duration for -detach-after %q (duration format: 0, 300s, 22h30m, ...)", *fs.DetachAfter)
		}
		p.DetachAfter = &dur
	}
	return p, nil
}

func stripNetworkSuffix(ctx *serviceContext, name string) (string, *network, error) {
	if ctx.network != nil {
		return name, ctx.network, nil
	}

	l := strings.SplitN(name, "/", 2)
	if len(l) != 2 {
		return "", nil, fmt.Errorf("missing network name")
	}
	name = l[0]
	netName := l[1]

	for _, network := range ctx.user.networks {
		if netName == network.GetName() {
			return name, network, nil
		}
	}

	return "", nil, fmt.Errorf("unknown network %q", netName)
}

func handleServiceChannelCreate(ctx *serviceContext, params []string) error {
	if len(params) < 1 {
		return fmt.Errorf("expected at least one argument")
	}
	name := params[0]

	fs := newChannelFlagSet()
	if err := fs.Parse(params[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}

	name, network, err := stripNetworkSuffix(ctx, name)
	if err != nil {
		return err
	}
	p, err := fs.params()
	if err != nil {
		return err
	}

	if err := ctx.adminService().CreateChannel(ctx, ctx.user.Username, network.ID, name, p); err != nil {
		return channelServiceError(err, "failed to create channel")
	}

	ctx.print(fmt.Sprintf("created channel %q", name))
	return nil
}

func handleServiceChannelUpdate(ctx *serviceContext, params []string) error {
	if len(params) < 1 {
		return fmt.Errorf("expected at least one argument")
	}
	name := params[0]

	fs := newChannelFlagSet()
	if err := fs.Parse(params[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}

	name, network, err := stripNetworkSuffix(ctx, name)
	if err != nil {
		return err
	}
	p, err := fs.params()
	if err != nil {
		return err
	}

	if err := ctx.adminService().UpdateChannel(ctx, ctx.user.Username, network.ID, name, p); err != nil {
		return channelServiceError(err, "failed to update channel")
	}

	ctx.print(fmt.Sprintf("updated channel %q", name))
	return nil
}

func handleServiceChannelDelete(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument")
	}
	name := params[0]

	name, network, err := stripNetworkSuffix(ctx, name)
	if err != nil {
		return err
	}

	if err := ctx.adminService().DeleteChannel(ctx, ctx.user.Username, network.ID, name); err != nil {
		return channelServiceError(err, "failed to delete channel")
	}

	ctx.print(fmt.Sprintf("deleted channel %q", name))
	return nil
}

const deviceCertificateDisplayBytes = 6

func handleServiceDeviceCertificateStatus(ctx *serviceContext, params []string) error {
	if len(params) != 0 {
		return fmt.Errorf("expected no argument")
	}

	certs, err := ctx.adminService().ListDeviceCertificates(ctx, ctx.user.Username)
	if err != nil {
		return fmt.Errorf("could not get device certificates: %v", err)
	}

	if len(certs) == 0 {
		ctx.print("No device certificate configured.")
		return nil
	}

	for _, cert := range certs {
		h := strings.ToUpper(cert.Fingerprint[:min(len(cert.Fingerprint), 2*deviceCertificateDisplayBytes)])
		var sb strings.Builder
		for i, r := range h {
			if i > 0 && i%2 == 0 {
				sb.WriteByte(':')
			}
			sb.WriteRune(r)
		}
		s := fmt.Sprintf("%v [%v] [%v] [%v]", sb.String(), cert.LastIP, cert.Label, cert.LastUsed.Format(time.DateTime))
		ctx.print(s)
	}
	return nil
}

func handleServiceDeviceCertificateCreate(ctx *serviceContext, params []string) error {
	if ctx.dc != nil && ctx.dc.appPassword.ID != "" {
		ctx.adminService().RecordAuditDenial(ctx, "credentials.device-certificate.create")
		return adminapi.ErrForbidden
	}
	fs := newFlagSet()
	fingerprint := fs.String("fingerprint", "", "")
	label := fs.String("label", "", "")

	if !ctx.srv.Config().ClientCertAuth {
		return fmt.Errorf("client certification authentication is disabled")
	}

	if err := fs.Parse(params); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument: %v", fs.Arg(0))
	}
	if *fingerprint == "" && ctx.dc != nil {
		if cert := ctx.dc.conn.conn.GetPeerCertificate(); cert != nil {
			h := sha512.Sum512(cert.Raw)
			s := strings.ToUpper(hex.EncodeToString(h[:]))
			var sb strings.Builder
			for i, r := range s {
				if i > 0 && i%2 == 0 {
					sb.WriteByte(':')
				}
				sb.WriteRune(r)
			}
			*fingerprint = sb.String()
		}
	}
	if *fingerprint == "" {
		return fmt.Errorf("flag -fingerprint is required when no TLS client certificate is used")
	}
	if *label == "" {
		return fmt.Errorf("flag -label is required")
	}

	h, err := hex.DecodeString(strings.ReplaceAll(*fingerprint, ":", ""))
	if err != nil || len(h) != sha512.Size {
		return fmt.Errorf("the certificate fingerprint must be hex-encoded SHA-512")
	}

	cert := database.DeviceCertificate{
		Label:       *label,
		Fingerprint: h,
	}
	var addr net.Addr
	if ctx.dc != nil {
		addr = ctx.dc.conn.RemoteAddr()
	}
	cert.MarkUsed(addr)
	if err := ctx.srv.db.StoreDeviceCertificate(ctx, ctx.user.ID, &cert); err == database.ErrDuplicateDeviceCertificate {
		return fmt.Errorf("this device certificate fingerprint already exists")
	} else if err != nil {
		return fmt.Errorf("could not create device certificate: %v", err)
	}

	ctx.adminService().recordAudit(ctx, "credentials.device-certificate.create", ctx.user.Username, nil)
	ctx.print(fmt.Sprintf("created device certificate %q", *fingerprint))
	return nil
}

func handleServiceDeviceCertificateDelete(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument")
	}
	fingerprint := params[0]

	h, err := hex.DecodeString(strings.ReplaceAll(fingerprint, ":", ""))
	if err != nil || len(h) > sha512.Size || len(h) < deviceCertificateDisplayBytes {
		return fmt.Errorf("the certificate fingerprint must be hex-encoded SHA-256")
	}

	certs, err := ctx.adminService().ListDeviceCertificates(ctx, ctx.user.Username)
	if err != nil {
		return fmt.Errorf("could not get device certificate: %v", err)
	}
	var c *adminapi.DeviceCertificate
	prefix := hex.EncodeToString(h)
	for _, cert := range certs {
		if strings.HasPrefix(cert.Fingerprint, prefix) {
			if c != nil {
				return fmt.Errorf("multiple device certificates match this fingerprint prefix; pass the full fingerprint")
			}
			c = &cert
		}
	}
	if c == nil {
		return fmt.Errorf("no device certificate found for fingerprint %q", fingerprint)
	}

	if err := ctx.adminService().DeleteDeviceCertificate(ctx, ctx.user.Username, c.ID); err != nil {
		return fmt.Errorf("could not delete device certificate: %v", err)
	}
	ctx.print(fmt.Sprintf("deleted device certificate %q", fingerprint))
	return nil
}

func handleServiceServerStatus(ctx *serviceContext, params []string) error {
	if len(params) != 0 {
		return fmt.Errorf("expected no argument")
	}

	dbStats, err := ctx.srv.db.Stats(ctx)
	if err != nil {
		return err
	}
	serverStats := ctx.srv.Stats()
	ctx.print(fmt.Sprintf("%v/%v users, %v downstreams, %v upstreams, %v networks, %v channels", serverStats.Users, dbStats.Users, serverStats.Downstreams, serverStats.Upstreams, dbStats.Networks, dbStats.Channels))
	return nil
}

func handleServiceServerNotice(ctx *serviceContext, params []string) error {
	if len(params) != 1 {
		return fmt.Errorf("expected exactly one argument")
	}
	sent, total, err := ctx.adminService().broadcast(ctx, params[0])
	if err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			return err
		}
		ctx.print(fmt.Sprintf("sent to %v/%v downstream connections", sent, total))
		return err
	}
	ctx.print(fmt.Sprintf("sent to %v/%v downstream connections", sent, total))
	return nil
}

func parseOnOff(s string) (bool, error) {
	switch strings.ToLower(s) {
	case "on":
		return true, nil
	case "off":
		return false, nil
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		return false, fmt.Errorf("expected on or off, got %q", s)
	}
	return b, nil
}

func handleServiceServerDebug(ctx *serviceContext, params []string) error {
	if len(params) < 1 || len(params) > 3 {
		return fmt.Errorf("expected between one and three arguments")
	}
	logs := ctx.srv.Logging
	if logs == nil {
		return fmt.Errorf("runtime log configuration is not available")
	}

	if strings.EqualFold(params[0], "status") {
		if len(params) != 1 {
			return fmt.Errorf("status takes no arguments")
		}
		ctx.print(fmt.Sprintf("global log level: %v", logs.Level()))
		targets := logs.DebugTargets()
		if len(targets) == 0 {
			ctx.print("no per-user debug targets")
		}
		for _, t := range targets {
			if t.Network == "" {
				ctx.print(fmt.Sprintf("debug target: user %q (all networks)", t.User))
			} else {
				ctx.print(fmt.Sprintf("debug target: user %q, network %q", t.User, t.Network))
			}
		}
		return nil
	}

	enabled, err := parseOnOff(params[0])
	if err != nil {
		return err
	}

	if len(params) == 1 {
		previous := logs.SetDebug(enabled)
		if previous != enabled {
			if enabled {
				ctx.srv.Logger.Info("enabling debug logging")
			} else {
				ctx.srv.Logger.Info("disabling debug logging")
			}
		}
		ctx.print(fmt.Sprintf("global log level: %v", logs.Level()))
		return nil
	}

	username := params[1]
	var network string
	if len(params) == 3 {
		network = params[2]
	}
	desc := fmt.Sprintf("user %q", username)
	if network != "" {
		desc += fmt.Sprintf(", network %q", network)
	}
	attrs := []any{"target_user", username, "target_network", network}
	changed, err := ctx.srv.setDebugTarget(ctx, username, network, enabled)
	if err != nil {
		return err
	}
	if enabled {
		if changed {
			ctx.srv.Logger.Info("enabling debug logging for target", attrs...)
			ctx.print("enabled debug logging for " + desc)
		} else {
			ctx.print("debug logging already enabled for " + desc)
		}
	} else {
		if changed {
			ctx.srv.Logger.Info("disabling debug logging for target", attrs...)
			ctx.print("disabled debug logging for " + desc)
		} else {
			return fmt.Errorf("debug logging is not enabled for %v", desc)
		}
	}
	return nil
}
