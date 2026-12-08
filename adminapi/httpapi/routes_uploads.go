package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func (h *handler) handleUploads(w http.ResponseWriter, r *http.Request) {
	usage, err := h.svc.Uploads(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (h *handler) handleDeleteUpload(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteUpload(r.Context(), r.PathValue("username"), r.PathValue("upload")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *Client) Uploads(ctx context.Context, username string) (adminapi.UploadUsage, error) {
	path := "/v1/server/uploads"
	if username != "" {
		path = "/v1/users/" + url.PathEscape(username) + "/uploads"
	}
	var usage adminapi.UploadUsage
	err := c.do(ctx, http.MethodGet, path, nil, &usage)
	return usage, err
}

func (c *Client) DeleteUpload(ctx context.Context, username, id string) error {
	return c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(username)+"/uploads/"+url.PathEscape(id), nil, nil)
}
