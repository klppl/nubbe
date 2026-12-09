package webadmin

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

type attrPair struct {
	Key string
	Val string
}

// extraPageDefs and extraFragmentDefs let feature-area files register their
// templates from init functions, in addition to the core ones below.
var (
	extraPageDefs     = map[string][]string{}
	extraFragmentDefs = map[string]string{}
)

// registerPage registers a page template; layout.html is prepended.
func registerPage(name string, files ...string) {
	extraPageDefs[name] = append([]string{"templates/layout.html"}, files...)
}

// registerFragment registers a standalone fragment template.
func registerFragment(name, file string) {
	extraFragmentDefs[name] = file
}

type templateSet struct {
	pages     map[string]*template.Template
	fragments map[string]*template.Template
}

func loadTemplates(prefix string) (*templateSet, error) {
	funcs := template.FuncMap{
		"url": func(p string) string {
			if p == "" || p == "/" {
				if prefix == "" {
					return "/"
				}
				return prefix + "/"
			}
			if !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			return prefix + p
		},
		"pathEscape": url.PathEscape,
		"add":        func(a, b int) int { return a + b },
		"sub":        func(a, b int) int { return a - b },
		// asset returns the URL of a static file with a content hash, so
		// browsers fetch the new file after an upgrade.
		"asset": func(name string) string {
			return prefix + "/static/" + name + "?v=" + staticVersion(name)
		},
		// dict builds a map from key/value pairs, for passing several values
		// to a nested template.
		"dict": func(kv ...any) (map[string]any, error) {
			if len(kv)%2 != 0 {
				return nil, fmt.Errorf("dict: odd number of arguments")
			}
			m := make(map[string]any, len(kv)/2)
			for i := 0; i < len(kv); i += 2 {
				k, ok := kv[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict: key %v is not a string", kv[i])
				}
				m[k] = kv[i+1]
			}
			return m, nil
		},
		"formatTime": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return t.UTC().Format("2006-01-02 15:04:05 UTC")
		},
		"formatUptime": func(started time.Time) string {
			if started.IsZero() {
				return "—"
			}
			d := time.Since(started)
			if d < 0 {
				d = 0
			}
			days := int(d.Hours()) / 24
			hours := int(d.Hours()) % 24
			mins := int(d.Minutes()) % 60
			secs := int(d.Seconds()) % 60
			switch {
			case days > 0:
				return fmt.Sprintf("%dd %dh %dm", days, hours, mins)
			case hours > 0:
				return fmt.Sprintf("%dh %dm", hours, mins)
			case mins > 0:
				return fmt.Sprintf("%dm %ds", mins, secs)
			default:
				return fmt.Sprintf("%ds", secs)
			}
		},
		"stateClass": func(s adminapi.ConnState) string {
			switch s {
			case adminapi.Connected:
				return "connected"
			case adminapi.Connecting:
				return "connecting"
			case adminapi.Disconnected:
				return "disconnected"
			case adminapi.Disabled:
				return "disabled"
			default:
				return "unknown"
			}
		},
		"levelClass": func(l slog.Level) string {
			switch {
			case l >= slog.LevelError:
				return "error"
			case l >= slog.LevelWarn:
				return "warn"
			case l >= slog.LevelInfo:
				return "info"
			default:
				return "debug"
			}
		},
		"levelString": func(l slog.Level) string {
			return l.String()
		},
		"joinLines": func(lines []string) string {
			return strings.Join(lines, "\n")
		},
		"sortedAttrs": func(m map[string]string) []attrPair {
			if len(m) == 0 {
				return nil
			}
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			pairs := make([]attrPair, 0, len(keys))
			for _, k := range keys {
				pairs = append(pairs, attrPair{Key: k, Val: m[k]})
			}
			return pairs
		},
	}

	pageDefs := map[string][]string{
		"login":        {"templates/layout.html", "templates/login.html"},
		"dashboard":    {"templates/layout.html", "templates/dashboard.html", "templates/status_fragment.html"},
		"users":        {"templates/layout.html", "templates/users.html"},
		"sessions":     {"templates/layout.html", "templates/sessions.html"},
		"user_form":    {"templates/layout.html", "templates/user_form.html"},
		"networks":     {"templates/layout.html", "templates/networks.html"},
		"network_form": {"templates/layout.html", "templates/network_form.html"},
		"logs":         {"templates/layout.html", "templates/logs.html", "templates/logs_fragment.html"},
		"error":        {"templates/layout.html", "templates/error.html"},
	}

	fragmentDefs := map[string]string{
		"status_fragment": "templates/status_fragment.html",
		"logs_fragment":   "templates/logs_fragment.html",
	}

	maps.Copy(pageDefs, extraPageDefs)
	maps.Copy(fragmentDefs, extraFragmentDefs)

	ts := &templateSet{
		pages:     make(map[string]*template.Template, len(pageDefs)),
		fragments: make(map[string]*template.Template, len(fragmentDefs)),
	}

	for name, files := range pageDefs {
		tmpl, err := template.New("layout.html").Funcs(funcs).ParseFS(templateFS, files...)
		if err != nil {
			return nil, fmt.Errorf("parse page template %q: %w", name, err)
		}
		ts.pages[name] = tmpl
	}

	for name, file := range fragmentDefs {
		tmpl, err := template.New(name).Funcs(funcs).ParseFS(templateFS, file)
		if err != nil {
			return nil, fmt.Errorf("parse fragment template %q: %w", name, err)
		}
		ts.fragments[name] = tmpl
	}

	return ts, nil
}

var staticVersions sync.Map

// staticVersion returns a short hash of an embedded static file.
func staticVersion(name string) string {
	if v, ok := staticVersions.Load(name); ok {
		return v.(string)
	}
	b, err := staticFS.ReadFile("static/" + name)
	if err != nil {
		return "0"
	}
	sum := sha256.Sum256(b)
	v := hex.EncodeToString(sum[:6])
	staticVersions.Store(name, v)
	return v
}

func staticFileHandler() (http.Handler, error) {
	sub, err := fs.Sub(staticFS, "static")
	if err != nil {
		return nil, err
	}
	return http.FileServerFS(sub), nil
}

func (s *server) renderPage(w http.ResponseWriter, status int, name string, data any) {
	tmpl, ok := s.tmpls.pages[name]
	if !ok {
		s.logger.Error("unknown page template", "template", name)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, "layout.html", data); err != nil {
		s.logger.Error("render page template", "template", name, "err", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *server) renderFragment(w http.ResponseWriter, status int, name string, data any) {
	tmpl, ok := s.tmpls.fragments[name]
	if !ok {
		s.logger.Error("unknown fragment template", "template", name)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		s.logger.Error("render fragment template", "template", name, "err", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}
