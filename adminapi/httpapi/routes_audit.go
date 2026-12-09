package httpapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func (h *handler) handleAudit(w http.ResponseWriter, r *http.Request) {
	var limit int
	if value := r.URL.Query().Get("limit"); value != "" {
		var err error
		limit, err = strconv.Atoi(value)
		if err != nil || limit <= 0 {
			h.writeServiceError(w, r, adminapi.InvalidError("audit limit must be between 1 and 1000"))
			return
		}
	}
	entries, err := h.svc.ListAudit(r.Context(), limit)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

func (c *Client) ListAudit(ctx context.Context, limit int) ([]adminapi.AuditEntry, error) {
	path := "/v1/server/audit"
	if limit != 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	var entries []adminapi.AuditEntry
	err := c.do(ctx, http.MethodGet, path, nil, &entries)
	return entries, err
}
