package httpapi

import (
	"context"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

type importAccountConfigRequest struct {
	Config adminapi.AccountConfig `json:"config"`
	adminapi.AccountConfigImportOptions
}

func (h *handler) handleExportAccountConfig(w http.ResponseWriter, r *http.Request) {
	doc, err := h.svc.ExportAccountConfig(r.Context(), r.PathValue("username"), r.URL.Query().Get("include_secrets") == "true")
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, doc)
}

func (h *handler) handleImportAccountConfig(w http.ResponseWriter, r *http.Request) {
	var req importAccountConfigRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	summary, err := h.svc.ImportAccountConfig(r.Context(), r.PathValue("username"), req.Config, req.AccountConfigImportOptions)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func accountConfigPath(username string) string {
	return "/v1/users/" + url.PathEscape(username) + "/config"
}

func (c *Client) ExportAccountConfig(ctx context.Context, username string, includeSecrets bool) (adminapi.AccountConfig, error) {
	path := accountConfigPath(username)
	if includeSecrets {
		path += "?include_secrets=true"
	}
	var out adminapi.AccountConfig
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *Client) ImportAccountConfig(ctx context.Context, username string, doc adminapi.AccountConfig, options adminapi.AccountConfigImportOptions) (adminapi.AccountConfigSummary, error) {
	payload := importAccountConfigRequest{Config: doc, AccountConfigImportOptions: options}
	var out adminapi.AccountConfigSummary
	err := c.do(ctx, http.MethodPost, accountConfigPath(username), payload, &out)
	return out, err
}
