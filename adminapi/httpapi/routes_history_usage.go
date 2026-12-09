package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func (h *handler) handleHistoryUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := h.svc.HistoryUsage(r.Context(), r.PathValue("username"), r.URL.Query().Get("expiry"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (c *Client) HistoryUsage(ctx context.Context, username, expiry string) (adminapi.HistoryUsage, error) {
	path := "/v1/server/history-usage"
	if username != "" {
		path = "/v1/users/" + url.PathEscape(username) + "/history-usage"
	}
	if expiry != "" {
		path += "?" + url.Values{"expiry": {expiry}}.Encode()
	}
	var usage adminapi.HistoryUsage
	err := c.do(ctx, http.MethodGet, path, nil, &usage)
	return usage, err
}
