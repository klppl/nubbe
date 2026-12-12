package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io/ioutil"
	"log/slog"
	"net"
	"net/http"
	_ "net/http/pprof"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/pires/go-proxyproto"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	"github.com/klppl/nubbe/auth"
	"github.com/klppl/nubbe/config"
	"github.com/klppl/nubbe/database"
	"github.com/klppl/nubbe/fileupload"
	"github.com/klppl/nubbe/identd"
	"github.com/klppl/nubbe/internal/bouncer"
	"github.com/klppl/nubbe/logging"
)

// TCP keep-alive interval for downstream TCP connections
const downstreamKeepAlive = 1 * time.Hour

type stringSliceFlag []string

func (v *stringSliceFlag) String() string {
	return fmt.Sprint([]string(*v))
}

func (v *stringSliceFlag) Set(s string) error {
	*v = append(*v, s)
	return nil
}

var (
	configPath string
	debug      bool

	tlsCert atomic.Value // *tls.Certificate

	logger = slog.New(slog.NewTextHandler(os.Stderr, nil))
)

// fatal logs an error and exits.
func fatal(msg string, args ...any) {
	logger.Error(msg, args...)
	os.Exit(1)
}

func loadConfig(ctx context.Context) (*config.Server, *bouncer.Config, error) {
	var raw *config.Server
	if configPath != "" {
		var err error
		raw, err = config.Load(configPath)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to load config file: %v", err)
		}
	} else {
		raw = config.Defaults()
	}

	var motd string
	if raw.MOTDPath != "" {
		b, err := ioutil.ReadFile(raw.MOTDPath)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to load MOTD: %v", err)
		}
		motd = strings.TrimSuffix(string(b), "\n")
	}

	var iconURL, iconPath string
	if strings.Contains(raw.Icon, "://") {
		if u, err := url.Parse(raw.Icon); err != nil {
			return nil, nil, fmt.Errorf("invalid icon URL: %v", err)
		} else if u.Scheme != "https" {
			return nil, nil, fmt.Errorf("unsupported icon URL scheme: %v", u.Scheme)
		}
		iconURL = raw.Icon
	} else if raw.Icon != "" {
		if _, err := os.Stat(raw.Icon); err != nil {
			return nil, nil, fmt.Errorf("failed to load icon: %v", err)
		}
		iconPath = raw.Icon
	}

	var authenticator auth.Authenticator
	for _, authCfg := range raw.Auth {
		a, err := auth.New(ctx, authCfg.Driver, authCfg.Source)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create authenticator %v: %v", authCfg.Driver, err)
		}
		if a.Plain != nil {
			if authenticator.Plain != nil {
				return nil, nil, fmt.Errorf("failed to load authenticators: multiple plain authentication methods specified")
			}
			authenticator.Plain = a.Plain
		}
		if a.OAuthBearer != nil {
			if authenticator.OAuthBearer != nil {
				return nil, nil, fmt.Errorf("failed to load authenticators: multiple OAuth authentication methods specified")
			}
			authenticator.OAuthBearer = a.OAuthBearer
		}
	}
	if authenticator.OAuthBearer != nil && authenticator.Plain == nil {
		authenticator.Plain = auth.OAuthPlainAuthenticator{
			OAuthBearer: authenticator.OAuthBearer,
		}
	}

	if raw.TLS != nil {
		cert, err := tls.LoadX509KeyPair(raw.TLS.CertPath, raw.TLS.KeyPath)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to load TLS certificate and key: %v", err)
		}
		tlsCert.Store(&cert)
	}

	var fileUploader fileupload.Uploader
	if raw.FileUpload != nil {
		var err error
		fileUploader, err = fileupload.NewWithLimits(raw.FileUpload.Driver, raw.FileUpload.Source, raw.FileUpload.Limits)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to create file uploader: %v", err)
		}
	}

	cfg := &bouncer.Config{
		BasicServer:  raw.BasicServer,
		IconURL:      iconURL,
		IconPath:     iconPath,
		MOTD:         motd,
		Auth:         &authenticator,
		FileUploader: fileUploader,
	}
	return raw, cfg, nil
}

// warnConfig logs warnings about questionable but valid configuration.
func warnConfig(raw *config.Server) {
	// A hostname without a dot can confuse clients
	if !strings.Contains(raw.Hostname, ".") {
		logger.Warn("hostname is not a fully qualified domain name", "hostname", raw.Hostname)
	}
}

func logOptions(cfg config.Log) logging.Options {
	opts := logging.Options{
		Level:      cfg.Level,
		Format:     cfg.Format,
		File:       cfg.File,
		MaxSizeMiB: cfg.MaxSizeMiB,
		MaxBackups: cfg.MaxBackups,
	}
	if opts.MaxBackups == 0 {
		opts.MaxBackups = -1 // explicit zero: keep no backups
	}
	return opts
}

func main() {
	var listen []string
	flag.Var((*stringSliceFlag)(&listen), "listen", "listening address")
	flag.StringVar(&configPath, "config", config.DefaultPath, "path to configuration file")
	flag.BoolVar(&debug, "debug", false, "enable debug logging")
	flag.Parse()

	cfg, serverCfg, err := loadConfig(context.Background())
	if err != nil {
		fatal("failed to load configuration", "err", err)
	}

	logs, err := logging.New(logOptions(cfg.Log))
	if err != nil {
		fatal("failed to set up logging", "err", err)
	}
	if debug {
		logs.SetDebug(true)
	}
	logger = logs.Logger()
	defer logs.Close()
	warnConfig(cfg)

	cfg.Listen = append(cfg.Listen, listen...)
	if len(cfg.Listen) == 0 {
		cfg.Listen = []string{":6697"}
	}

	db, err := database.Open(cfg.DB.Driver, cfg.DB.Source)
	if err != nil {
		fatal("failed to open database", "err", err)
	}

	srv := bouncer.NewServer(db)
	srv.SetLogging(logs)
	if err := srv.SetFileConfig(context.Background(), serverCfg); err != nil {
		fatal("failed to apply server settings", "err", err)
	}
	srv.SetListeners(cfg.Listen)
	srv.SetTLSConfigured(cfg.TLS != nil)

	if err := srv.SetFilePlugins(context.Background(), cfg.Plugins); err != nil {
		fatal("failed to initialize plugins", "err", err)
	}

	var tlsCfg *tls.Config
	if cfg.TLS != nil {
		tlsCfg = &tls.Config{
			ClientAuth: tls.RequestClientCert,
			GetCertificate: func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
				return tlsCert.Load().(*tls.Certificate), nil
			},
			GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
				cfg := tlsCfg.Clone()
				if !srv.Config().ClientCertAuth {
					cfg.ClientAuth = tls.NoClientCert
				}
				return cfg, nil
			},
		}
	}

	fileUploadHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := srv.Config()
		h := fileupload.Handler{
			Uploader:    cfg.FileUploader,
			DB:          db,
			Auth:        cfg.Auth,
			HTTPOrigins: cfg.HTTPOrigins,
		}
		h.ServeHTTP(w, r)
	})

	iconHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := srv.Config()
		if cfg.IconPath == "" {
			http.NotFound(w, r)
			return
		}
		http.ServeFile(w, r, cfg.IconPath)
	})

	httpMux := http.NewServeMux()
	httpMux.Handle("/socket", srv)
	httpMux.Handle("/uploads", fileUploadHandler)
	httpMux.Handle("/uploads/", fileUploadHandler)
	httpMux.Handle("/icon", iconHandler)

	var httpServers []*http.Server
	for _, listen := range cfg.Listen {
		listen := listen // copy
		listenURI := listen
		if !strings.Contains(listenURI, ":/") {
			// This is a raw domain name, make it an URL with an empty scheme
			listenURI = "//" + listenURI
		}
		u, err := url.Parse(listenURI)
		if err != nil {
			fatal("failed to parse listen URI", "listen", listen, "err", err)
		}

		switch u.Scheme {
		case "ircs", "":
			if tlsCfg == nil {
				fatal("failed to listen: missing TLS configuration", "listen", listen)
			}
			addr := withDefaultPort(u.Host, "6697")
			listenAndServeIRC(srv, listen, "tcp", addr, tlsCfg)
		case "irc":
			if !isLoopbackHost(u.Hostname()) {
				fatal("Plain-text IRC listening host must be loopback (localhost, 127.0.0.0/8 or ::1) unless marked as insecure", "listen", listen)
			}
			fallthrough
		case "irc+insecure":
			warnPlaintextListener(listen, u.Hostname())
			addr := withDefaultPort(u.Host, "6667")
			listenAndServeIRC(srv, listen, "tcp", addr, nil)
		case "unix":
			path := u.Host + u.Path
			listenAndServeIRC(srv, listen, "unix", path, nil)
			if err := os.Chmod(path, 0775); err != nil {
				logger.Warn("failed to chmod Unix IRC socket", "err", err)
			}
		case "unix+admin":
			path := u.Host + u.Path
			if path == "" {
				path = config.DefaultUnixAdminPath
			}
			listenAndServeAdmin(srv, listen, path)
			// TODO: this is racy
			if err := os.Chmod(path, 0600); err != nil {
				fatal("failed to chmod Unix admin socket", "err", err)
			}
		case "wss":
			if tlsCfg == nil {
				fatal("failed to listen: missing TLS configuration", "listen", listen)
			}
			addr := withDefaultPort(u.Host, "https")
			httpSrv := listenAndServeHTTP(srv, listen, "tcp", addr, tlsCfg)
			httpServers = append(httpServers, httpSrv)
		case "ws":
			if !isLoopbackHost(u.Hostname()) {
				fatal("Plain-text WebSocket listening host must be loopback (localhost, 127.0.0.0/8 or ::1) unless marked as insecure", "listen", listen)
			}
			fallthrough
		case "ws+insecure":
			warnPlaintextListener(listen, u.Hostname())
			addr := withDefaultPort(u.Host, "http")
			httpSrv := listenAndServeHTTP(srv, listen, "tcp", addr, nil)
			httpServers = append(httpServers, httpSrv)
		case "ws+unix":
			path := u.Host + u.Path
			httpSrv := listenAndServeHTTP(srv, listen, "unix", path, nil)
			if err := os.Chmod(path, 0775); err != nil {
				logger.Warn("failed to chmod Unix WS socket", "err", err)
			}
			httpServers = append(httpServers, httpSrv)
		case "ident":
			if srv.Identd == nil {
				srv.Identd = identd.New()
			}
			addr := withDefaultPort(u.Host, "113")
			listenAndServeIdent(srv, listen, "tcp", addr)
		case "http+prometheus":
			// Only allow localhost as listening host for security reasons.
			hostname, _, err := net.SplitHostPort(u.Host)
			if err != nil {
				fatal("invalid host in URI", "listen", listen, "err", err)
			} else if !isLoopbackHost(hostname) {
				fatal("Prometheus listening host must be loopback (localhost, 127.0.0.0/8 or ::1) unless marked as insecure", "listen", listen)
			}

			fallthrough
		case "http+insecure+prometheus":
			warnPlaintextListener(listen, u.Hostname())
			if srv.MetricsRegistry == nil {
				srv.MetricsRegistry = prometheus.DefaultRegisterer
			}

			metricsHandler := promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{
				MaxRequestsInFlight: 10,
				Timeout:             10 * time.Second,
				EnableOpenMetrics:   true,
			})
			metricsHandler = promhttp.InstrumentMetricHandler(prometheus.DefaultRegisterer, metricsHandler)

			httpSrv := listenAndServeHTTP(metricsHandler, listen, "tcp", u.Host, nil)
			httpServers = append(httpServers, httpSrv)
		case "http+pprof":
			// Only allow localhost as listening host for security reasons.
			// Users can always explicitly setup reverse proxies if desirable.
			hostname, _, err := net.SplitHostPort(u.Host)
			if err != nil {
				fatal("invalid host in URI", "listen", listen, "err", err)
			} else if !isLoopbackHost(hostname) {
				fatal("pprof listening host must be loopback (localhost, 127.0.0.0/8 or ::1)", "listen", listen)
			}

			// net/http/pprof registers its handlers in http.DefaultServeMux
			httpSrv := listenAndServeHTTP(http.DefaultServeMux, listen, "tcp", u.Host, nil)
			httpServers = append(httpServers, httpSrv)
		case "https":
			if tlsCfg == nil {
				fatal("failed to listen: missing TLS configuration", "listen", listen)
			}
			addr := withDefaultPort(u.Host, "https")
			httpSrv := listenAndServeHTTP(httpMux, listen, "tcp", addr, tlsCfg)
			httpServers = append(httpServers, httpSrv)
		case "http":
			if !isLoopbackHost(u.Hostname()) {
				fatal("Plain-text HTTP listening host must be loopback (localhost, 127.0.0.0/8 or ::1) unless marked as insecure", "listen", listen)
			}
			fallthrough
		case "http+insecure":
			warnPlaintextListener(listen, u.Hostname())
			addr := withDefaultPort(u.Host, "http")
			httpSrv := listenAndServeHTTP(httpMux, listen, "tcp", addr, nil)
			httpServers = append(httpServers, httpSrv)
		case "http+unix":
			path := u.Host + u.Path
			httpSrv := listenAndServeHTTP(httpMux, listen, "unix", path, nil)
			if err := os.Chmod(path, 0775); err != nil {
				logger.Warn("failed to chmod Unix HTTP socket", "err", err)
			}
			httpServers = append(httpServers, httpSrv)
		case "http+admin", "http+admin+insecure", "https+admin", "http+admin+unix":
			httpServers = append(httpServers, listenAndServeWebAdmin(srv, listen, u, tlsCfg))
		case "unix+adminapi":
			httpServers = append(httpServers, listenAndServeAdminAPI(srv, listen, u))
		default:
			fatal("failed to listen: unsupported scheme", "listen", listen)
		}

		logger.Info("server listening", "listen", listen)
	}

	if db, ok := db.(database.MetricsCollectorDatabase); ok && srv.MetricsRegistry != nil {
		if err := db.RegisterMetrics(srv.MetricsRegistry); err != nil {
			fatal("failed to register database metrics", "err", err)
		}
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)

	if err := srv.Start(); err != nil {
		fatal("failed to start server", "err", err)
	}

	for sig := range sigCh {
		switch sig {
		case syscall.SIGHUP:
			logger.Info("reloading configuration")
			if err := logs.Reopen(); err != nil {
				logger.Error("failed to reopen log file", "err", err)
			}
			raw, serverCfg, err := loadConfig(context.Background())
			if err != nil {
				logger.Error("failed to reload configuration", "err", err)
			} else {
				if err := logs.Apply(logOptions(raw.Log)); err != nil {
					logger.Warn("failed to apply log configuration", "err", err)
				}
				if err := srv.SetFilePlugins(context.Background(), raw.Plugins); err != nil {
					logger.Error("failed to reload plugins", "err", err)
				}
				warnConfig(raw)
				// The message store is selected at startup.
				serverCfg.MsgStore = srv.Config().MsgStore
				if err := srv.SetFileConfig(context.Background(), serverCfg); err != nil {
					logger.Error("failed to reload server settings", "err", err)
				}
			}
		case syscall.SIGINT, syscall.SIGTERM:
			for _, httpSrv := range httpServers {
				if err := httpSrv.Close(); err != nil {
					logger.Error("failed to close HTTP server", "err", err)
				}
			}
			srv.Shutdown()
			return
		}
	}
}

func listenAndServeIRC(srv *bouncer.Server, label, network, addr string, tlsConfig *tls.Config) {
	lc := net.ListenConfig{
		KeepAlive: downstreamKeepAlive,
	}
	ln, err := lc.Listen(context.Background(), network, addr)
	if err != nil {
		fatal("failed to start listener", "listen", label, "err", err)
	}

	if tlsConfig != nil {
		ircsTLSConfig := tlsConfig.Clone()
		ircsTLSConfig.NextProtos = []string{"irc"}
		ln = tls.NewListener(ln, ircsTLSConfig)
	}
	ln = proxyProtoListener(ln, srv)

	go func() {
		if err := srv.Serve(ln); err != nil {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()
}

func listenAndServeAdmin(srv *bouncer.Server, label, path string) {
	ln, err := net.Listen("unix", path)
	if err != nil {
		fatal("failed to start listener", "listen", label, "err", err)
	}

	ln = proxyProtoListener(ln, srv)

	go func() {
		if err := srv.ServeAdmin(ln); err != nil {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()
}

func listenAndServeHTTP(h http.Handler, label, network, addr string, tlsConfig *tls.Config) *http.Server {
	ln, err := net.Listen(network, addr)
	if err != nil {
		fatal("failed to start listener", "listen", label, "err", err)
	}

	if tlsConfig != nil {
		httpsTLSConfig := tlsConfig.Clone()
		httpsTLSConfig.NextProtos = []string{"h2", "http/1.1"}
		ln = tls.NewListener(ln, httpsTLSConfig)
	}

	const idleTimeout = 2 * time.Minute
	h = h2c.NewHandler(h, &http2.Server{IdleTimeout: idleTimeout})

	httpSrv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idleTimeout,
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()

	return httpSrv
}

func listenAndServeIdent(srv *bouncer.Server, label, network, addr string) {
	ln, err := net.Listen(network, addr)
	if err != nil {
		fatal("failed to start listener", "listen", label, "err", err)
	}

	ln = proxyProtoListener(ln, srv)
	ln = bouncer.NewRetryListener(ln)

	go func() {
		if err := srv.Identd.Serve(ln); err != nil {
			logger.Error("failed to serve", "listen", label, "err", err)
		}
	}()
}

func proxyProtoListener(ln net.Listener, srv *bouncer.Server) net.Listener {
	return &proxyproto.Listener{
		Listener: ln,
		Policy: func(upstream net.Addr) (proxyproto.Policy, error) {
			switch upstream := upstream.(type) {
			case *net.TCPAddr:
				if srv.Config().AcceptProxyIPs.Contains(upstream.IP) {
					return proxyproto.USE, nil
				}
			case *net.UnixAddr:
				if srv.Config().AcceptProxyUnix {
					return proxyproto.USE, nil
				}
			}
			return proxyproto.IGNORE, nil
		},
		ReadHeaderTimeout: 5 * time.Second,
	}
}

func withDefaultPort(addr, port string) string {
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr += ":" + port
	}
	return addr
}
