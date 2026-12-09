package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

type appPasswordRequest struct {
	Name string `json:"name"`
}

func (h *handler) handleAppPasswords(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListAppPasswords(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *handler) handleCreateAppPassword(w http.ResponseWriter, r *http.Request) {
	var req appPasswordRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	item, err := h.svc.CreateAppPassword(r.Context(), r.PathValue("username"), req.Name)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, item)
}

func (h *handler) handleRevokeAppPassword(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.RevokeAppPassword(r.Context(), r.PathValue("username"), r.PathValue("id")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *Client) ListAppPasswords(ctx context.Context, username string) ([]adminapi.AppPassword, error) {
	var items []adminapi.AppPassword
	err := c.do(ctx, http.MethodGet, appPasswordsPath(username), nil, &items)
	return items, err
}

func (c *Client) CreateAppPassword(ctx context.Context, username, name string) (adminapi.CreatedAppPassword, error) {
	var item adminapi.CreatedAppPassword
	err := c.do(ctx, http.MethodPost, appPasswordsPath(username), appPasswordRequest{Name: name}, &item)
	return item, err
}

func (c *Client) RevokeAppPassword(ctx context.Context, username, id string) error {
	return c.do(ctx, http.MethodDelete, appPasswordsPath(username)+"/"+url.PathEscape(id), nil, nil)
}

func appPasswordsPath(username string) string {
	return "/v1/users/" + url.PathEscape(username) + "/app-passwords"
}
