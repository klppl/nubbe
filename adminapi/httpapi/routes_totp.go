package httpapi

import (
	"context"
	"net/http"
	"net/url"
)

func (h *handler) handleResetBrowserTOTP(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.ResetBrowserTOTP(r.Context(), r.PathValue("username")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *Client) ResetBrowserTOTP(ctx context.Context, username string) error {
	return c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(username)+"/browser-totp", nil, nil)
}
