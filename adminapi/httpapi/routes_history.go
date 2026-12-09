package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// registerHistoryRoutes registers the v1 JSON routes of the history area.
func (h *handler) registerHistoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/users/{username}/networks/{id}/history/targets", h.handleHistoryTargets)
	mux.HandleFunc("GET /v1/users/{username}/networks/{id}/history", h.handleHistory)
}

func (h *handler) handleHistoryTargets(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	targets, err := h.svc.ListHistoryTargets(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if targets == nil {
		targets = []adminapi.HistoryTarget{}
	}
	writeJSON(w, http.StatusOK, targets)
}

// ParseHistoryQuery reads a history query from URL parameters: target, text,
// from, before and after (RFC 3339), cursor and limit.
func ParseHistoryQuery(v url.Values) (adminapi.HistoryQuery, error) {
	q := adminapi.HistoryQuery{
		Target: v.Get("target"),
		Text:   v.Get("text"),
		From:   v.Get("from"),
		Cursor: v.Get("cursor"),
		Export: v.Get("export") == "1",
	}
	for _, f := range []struct {
		name string
		dst  *time.Time
	}{{"before", &q.Before}, {"after", &q.After}} {
		if s := v.Get(f.name); s != "" {
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return q, adminapi.InvalidError(fmt.Sprintf("invalid %s time %q (want RFC 3339)", f.name, s))
			}
			*f.dst = t
		}
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil {
			return q, adminapi.InvalidError(fmt.Sprintf("invalid limit %q", s))
		}
		q.Limit = n
	}
	return q, nil
}

func historyQueryValues(q adminapi.HistoryQuery) url.Values {
	v := url.Values{}
	for name, s := range map[string]string{"target": q.Target, "text": q.Text, "from": q.From, "cursor": q.Cursor} {
		if s != "" {
			v.Set(name, s)
		}
	}
	if !q.Before.IsZero() {
		v.Set("before", q.Before.UTC().Format(time.RFC3339Nano))
	}
	if !q.After.IsZero() {
		v.Set("after", q.After.UTC().Format(time.RFC3339Nano))
	}
	if q.Limit != 0 {
		v.Set("limit", strconv.Itoa(q.Limit))
	}
	if q.Export {
		v.Set("export", "1")
	}
	return v
}

func (h *handler) handleHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	q, err := ParseHistoryQuery(r.URL.Query())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	msgs, err := h.svc.QueryHistory(r.Context(), r.PathValue("username"), id, q)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if msgs == nil {
		msgs = []adminapi.HistoryMessage{}
	}
	writeJSON(w, http.StatusOK, msgs)
}

func historyPath(username string, networkID int64) string {
	return "/v1/users/" + url.PathEscape(username) + "/networks/" + strconv.FormatInt(networkID, 10) + "/history"
}

func (c *Client) ListHistoryTargets(ctx context.Context, username string, networkID int64) ([]adminapi.HistoryTarget, error) {
	var out []adminapi.HistoryTarget
	err := c.do(ctx, http.MethodGet, historyPath(username, networkID)+"/targets", nil, &out)
	return out, err
}

func (c *Client) QueryHistory(ctx context.Context, username string, networkID int64, q adminapi.HistoryQuery) ([]adminapi.HistoryMessage, error) {
	var out []adminapi.HistoryMessage
	err := c.do(ctx, http.MethodGet, historyPath(username, networkID)+"?"+historyQueryValues(q).Encode(), nil, &out)
	return out, err
}
