package webadmin

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("history", "templates/history.html")
}

// registerHistoryRoutes registers the history browser. Unlike the other
// per-user pages, history is private: administrators can't read other
// users' messages here.
func (s *server) registerHistoryRoutes() {
	const base = "/users/{username}/networks/{id}/history"
	s.mux.Handle("GET "+base, s.requireAuth(http.HandlerFunc(s.handleHistory)))
	s.mux.Handle("GET "+base+"/export", s.requireAuth(http.HandlerFunc(s.handleHistoryExport)))
}

const historyPageSize = 100

type historyPageData struct {
	basePageData
	TargetUser  string
	NetworkID   int64
	NetworkName string
	Targets     []adminapi.HistoryTarget
	Target      string
	Text        string
	From        string
	Search      bool
	Messages    []adminapi.HistoryMessage
	OlderURL    string
	NewestURL   string
	BaseURL     string
	ExportText  string
	ExportJSON  string
}

func canReadHistory(current *adminapi.User, targetUsername string) bool {
	return current != nil && current.Username == targetUsername
}

// historyTarget checks access to a history route and loads the network.
func (s *server) historyTarget(w http.ResponseWriter, r *http.Request) (string, *adminapi.NetworkStatus) {
	target := r.PathValue("username")
	if !canReadHistory(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "History is private: you can only read your own.")
		return "", nil
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return "", nil
	}
	ns, err := s.svc.GetNetwork(r.Context(), target, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return "", nil
	}
	return target, ns
}

func historyURL(user string, id int64, suffix string, v url.Values) string {
	p := fmt.Sprintf("/users/%s/networks/%d/history%s", url.PathEscape(user), id, suffix)
	if len(v) > 0 {
		p += "?" + v.Encode()
	}
	return p
}

func (s *server) handleHistory(w http.ResponseWriter, r *http.Request) {
	user, ns := s.historyTarget(w, r)
	if ns == nil {
		return
	}
	form := r.URL.Query()
	d := &historyPageData{
		basePageData: s.newBaseData(r, "History — Nubbe admin", "networks"),
		TargetUser:   user,
		NetworkID:    ns.ID,
		NetworkName:  networkLabel(ns),
		Target:       strings.TrimSpace(form.Get("target")),
		Text:         strings.TrimSpace(form.Get("text")),
		From:         strings.TrimSpace(form.Get("from")),
		BaseURL:      historyURL(user, ns.ID, "", nil),
	}
	targets, err := s.svc.ListHistoryTargets(r.Context(), user, ns.ID)
	if errors.Is(err, adminapi.ErrHistoryUnavailable) {
		d.Error = err.Error()
		s.renderPage(w, http.StatusOK, "history", d)
		return
	} else if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d.Targets = targets

	q := adminapi.HistoryQuery{Target: d.Target, Text: d.Text, From: d.From, Limit: historyPageSize}
	q.Cursor = form.Get("cursor")
	if b := form.Get("before"); b != "" {
		if q.Before, err = time.Parse(time.RFC3339Nano, b); err != nil {
			s.renderError(w, r, http.StatusBadRequest, "Invalid page cursor.")
			return
		}
	}
	d.Search = q.IsSearch()
	if q.Target != "" || d.Search {
		msgs, err := s.svc.QueryHistory(r.Context(), user, ns.ID, q)
		if errors.Is(err, adminapi.ErrInvalid) {
			_, d.Error = mapServiceError(err)
		} else if err != nil {
			s.handleServiceError(w, r, err)
			return
		}
		d.Messages = msgs
		v := url.Values{}
		for k, s := range map[string]string{"target": q.Target, "text": q.Text, "from": q.From} {
			if s != "" {
				v.Set(k, s)
			}
		}
		v.Set("format", "text")
		d.ExportText = historyURL(user, ns.ID, "/export", v)
		v.Set("format", "json")
		d.ExportJSON = historyURL(user, ns.ID, "/export", v)
		v.Del("format")
		if !q.Before.IsZero() || q.Cursor != "" {
			d.NewestURL = historyURL(user, ns.ID, "", v)
		}
		if len(msgs) == q.Limit {
			if msgs[0].Cursor != "" {
				v.Set("cursor", msgs[0].Cursor)
			} else {
				v.Set("before", msgs[0].Time.UTC().Format(time.RFC3339Nano))
			}
			d.OlderURL = historyURL(user, ns.ID, "", v)
		}
	}
	s.renderPage(w, http.StatusOK, "history", d)
}

func (s *server) handleHistoryExport(w http.ResponseWriter, r *http.Request) {
	user, ns := s.historyTarget(w, r)
	if ns == nil {
		return
	}
	form := r.URL.Query()
	format := form.Get("format")
	if format == "" {
		format = "text"
	}
	q := adminapi.HistoryQuery{
		Target: strings.TrimSpace(form.Get("target")),
		Text:   strings.TrimSpace(form.Get("text")),
		From:   strings.TrimSpace(form.Get("from")),
	}
	var buf bytes.Buffer
	if _, err := adminapi.ExportHistory(r.Context(), s.svc, user, ns.ID, q, format, 0, &buf); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	name := "history"
	if q.Target != "" {
		name += "-" + strings.Map(func(r rune) rune {
			if strings.ContainsRune("\"\\/;\r\n", r) {
				return '_'
			}
			return r
		}, q.Target)
	}
	contentType, ext := "text/plain; charset=utf-8", ".txt"
	if format == "json" {
		contentType, ext = "application/json", ".json"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+ext))
	w.Header().Set("Cache-Control", "no-store")
	w.Write(buf.Bytes())
}
