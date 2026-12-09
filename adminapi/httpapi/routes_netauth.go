package httpapi

import (
	"net/http"
	"strconv"
)

func (h *handler) registerNetAuthRoutes(mux *http.ServeMux) {
	network := "/v1/users/{username}/networks/{id}"
	mux.HandleFunc(network+"/sasl", h.handleSASL)
	mux.HandleFunc(network+"/cert", h.handleCert)
	mux.HandleFunc(network+"/reconnect", h.handleReconnect)
	devices := "/v1/users/{username}/device-certificates"
	mux.HandleFunc(devices, h.handleDeviceCertificates)
	mux.HandleFunc(devices+"/{id}", h.handleDeviceCertificate)
}

func netAuthID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, CodeInvalid, "invalid id")
		return 0, false
	}
	return id, true
}

func (h *handler) handleSASL(w http.ResponseWriter, r *http.Request) {
	id, ok := netAuthID(w, r)
	if !ok {
		return
	}
	ctx, user := r.Context(), r.PathValue("username")
	switch r.Method {
	case http.MethodGet:
		status, err := h.svc.GetNetworkSASL(ctx, user, id)
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, (*SASLStatus)(status))
	case http.MethodPut:
		var req SetSASLPlainRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if req.Username == nil || req.Password == nil {
			writeError(w, http.StatusBadRequest, CodeInvalid, "username and password are required")
			return
		}
		mechanism := req.Mechanism
		if mechanism == "" {
			mechanism = "PLAIN"
		}
		h.writeNetAuthAction(w, r, h.svc.SetNetworkSASLPassword(ctx, user, id, mechanism, *req.Username, *req.Password))
	case http.MethodDelete:
		h.writeNetAuthAction(w, r, h.svc.ResetNetworkSASL(ctx, user, id))
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPut, http.MethodDelete)
	}
}

func (h *handler) handleCert(w http.ResponseWriter, r *http.Request) {
	id, ok := netAuthID(w, r)
	if !ok {
		return
	}
	ctx, user := r.Context(), r.PathValue("username")
	switch r.Method {
	case http.MethodGet:
		fp, err := h.svc.NetworkCertFingerprints(ctx, user, id)
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, (*CertFingerprints)(fp))
	case http.MethodPost:
		var req GenerateCertRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		fp, err := h.svc.GenerateNetworkCert(ctx, user, id, req.KeyType, req.Bits)
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, (*CertFingerprints)(fp))
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (h *handler) handleReconnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	id, ok := netAuthID(w, r)
	if !ok {
		return
	}
	h.writeNetAuthAction(w, r, h.svc.ReconnectNetwork(r.Context(), r.PathValue("username"), id))
}

func (h *handler) handleDeviceCertificates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	certs, err := h.svc.ListDeviceCertificates(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]DeviceCertificate, len(certs))
	for i, cert := range certs {
		out[i] = DeviceCertificate(cert)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleDeviceCertificate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		writeMethodNotAllowed(w, http.MethodDelete)
		return
	}
	id, ok := netAuthID(w, r)
	if !ok {
		return
	}
	h.writeNetAuthAction(w, r, h.svc.DeleteDeviceCertificate(r.Context(), r.PathValue("username"), id))
}

func (h *handler) writeNetAuthAction(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
