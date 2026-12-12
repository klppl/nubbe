package httpapi

import (
	"context"
	"net/http"

	"github.com/klppl/nubbe/adminapi"
)

// ImportCertRequest is the JSON body for POST .../certs/import.
type ImportCertRequest struct {
	PEM     string `json:"pem"`
	Pending bool   `json:"pending,omitempty"`
}

func (h *handler) registerCertRotationRoutes(mux *http.ServeMux) {
	base := "/v1/users/{username}/networks/{id}/certs"
	mux.HandleFunc("GET "+base, h.handleNetworkCerts)
	mux.HandleFunc("POST "+base+"/import", h.handleImportCert)
	mux.HandleFunc("POST "+base+"/stage", h.handleStageCert)
	mux.HandleFunc("POST "+base+"/activate", h.handleActivateCert)
	mux.HandleFunc("DELETE "+base+"/pending", h.handleDiscardCert)
}

func (h *handler) handleNetworkCerts(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	certs, err := h.svc.NetworkCerts(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, certs)
}

func (h *handler) handleImportCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req ImportCertRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	info, err := h.svc.ImportNetworkCert(r.Context(), r.PathValue("username"), id, []byte(req.PEM), req.Pending)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *handler) handleStageCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req GenerateCertRequest
	if r.ContentLength != 0 && !decodeJSONBody(w, r, &req) {
		return
	}
	info, err := h.svc.StageNetworkCert(r.Context(), r.PathValue("username"), id, req.KeyType, req.Bits)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (h *handler) handleActivateCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	certs, err := h.svc.ActivateNetworkCert(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, certs)
}

func (h *handler) handleDiscardCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	if err := h.svc.DiscardPendingNetworkCert(r.Context(), r.PathValue("username"), id); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (c *Client) NetworkCerts(ctx context.Context, username string, networkID int64) (*adminapi.NetworkCerts, error) {
	var out adminapi.NetworkCerts
	err := c.do(ctx, http.MethodGet, networkAuthPath(username, networkID, "certs"), nil, &out)
	return &out, err
}

func (c *Client) ImportNetworkCert(ctx context.Context, username string, networkID int64, pem []byte, pending bool) (*adminapi.CertInfo, error) {
	var out adminapi.CertInfo
	err := c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "certs/import"), ImportCertRequest{PEM: string(pem), Pending: pending}, &out)
	return &out, err
}

func (c *Client) StageNetworkCert(ctx context.Context, username string, networkID int64, keyType string, bits int) (*adminapi.CertInfo, error) {
	var out adminapi.CertInfo
	err := c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "certs/stage"), GenerateCertRequest{KeyType: keyType, Bits: bits}, &out)
	return &out, err
}

func (c *Client) ActivateNetworkCert(ctx context.Context, username string, networkID int64) (*adminapi.NetworkCerts, error) {
	var out adminapi.NetworkCerts
	err := c.do(ctx, http.MethodPost, networkAuthPath(username, networkID, "certs/activate"), nil, &out)
	return &out, err
}

func (c *Client) DiscardPendingNetworkCert(ctx context.Context, username string, networkID int64) error {
	return c.do(ctx, http.MethodDelete, networkAuthPath(username, networkID, "certs/pending"), nil, nil)
}
