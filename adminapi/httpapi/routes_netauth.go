package httpapi

import "net/http"

func (h *handler) registerNetAuthRoutes(mux *http.ServeMux) {
	network := "/v1/users/{username}/networks/{id}"
	mux.HandleFunc("GET "+network+"/sasl", h.handleGetSASL)
	mux.HandleFunc("PUT "+network+"/sasl", h.handleSetSASL)
	mux.HandleFunc("DELETE "+network+"/sasl", h.handleResetSASL)
	mux.HandleFunc("GET "+network+"/cert", h.handleGetCert)
	mux.HandleFunc("POST "+network+"/cert", h.handleGenerateCert)
	mux.HandleFunc("POST "+network+"/reconnect", h.handleReconnect)
	devices := "/v1/users/{username}/device-certificates"
	mux.HandleFunc("GET "+devices, h.handleDeviceCertificates)
	mux.HandleFunc("DELETE "+devices+"/{id}", h.handleDeviceCertificate)
}

func (h *handler) handleGetSASL(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	status, err := h.svc.GetNetworkSASL(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, (*SASLStatus)(status))
}

func (h *handler) handleSetSASL(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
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
	h.writeNetAuthAction(w, r, h.svc.SetNetworkSASLPassword(r.Context(), r.PathValue("username"), id, mechanism, *req.Username, *req.Password))
}

func (h *handler) handleResetSASL(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	h.writeNetAuthAction(w, r, h.svc.ResetNetworkSASL(r.Context(), r.PathValue("username"), id))
}

func (h *handler) handleGetCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	fp, err := h.svc.NetworkCertFingerprints(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, (*CertFingerprints)(fp))
}

func (h *handler) handleGenerateCert(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req GenerateCertRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	fp, err := h.svc.GenerateNetworkCert(r.Context(), r.PathValue("username"), id, req.KeyType, req.Bits)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, (*CertFingerprints)(fp))
}

func (h *handler) handleReconnect(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	h.writeNetAuthAction(w, r, h.svc.ReconnectNetwork(r.Context(), r.PathValue("username"), id))
}

func (h *handler) handleDeviceCertificates(w http.ResponseWriter, r *http.Request) {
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
	id, ok := parsePositiveID(w, r, "invalid id")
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
