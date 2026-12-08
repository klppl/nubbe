package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

type RevokedSessions struct {
	Revoked int `json:"revoked"`
}

func (h *handler) handleSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := h.svc.ListSessions(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if sessions == nil {
		sessions = []adminapi.AccountSession{}
	}
	writeJSON(w, http.StatusOK, sessions)
}

func (h *handler) handleRevokeSessions(w http.ResponseWriter, r *http.Request) {
	count, err := h.svc.RevokeSessions(r.Context(), r.PathValue("username"), r.PathValue("session"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, RevokedSessions{Revoked: count})
}

func (c *Client) ListSessions(ctx context.Context, username string) ([]adminapi.AccountSession, error) {
	var out []adminapi.AccountSession
	err := c.do(ctx, http.MethodGet, "/v1/users/"+url.PathEscape(username)+"/sessions", nil, &out)
	return out, err
}

func (c *Client) RevokeSessions(ctx context.Context, username, id string) (int, error) {
	var out RevokedSessions
	err := c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(username)+"/sessions/"+url.PathEscape(id), nil, &out)
	return out.Revoked, err
}
