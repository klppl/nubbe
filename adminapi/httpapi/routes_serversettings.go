package httpapi

import "net/http"

type serverSettingRequest struct {
	Value *string `json:"value"`
}

func (h *handler) handleServerSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	out, err := h.svc.GetServerSettings(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleServerSetting(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var err error
	switch r.Method {
	case http.MethodPut:
		var req serverSettingRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		if req.Value == nil {
			writeError(w, http.StatusBadRequest, CodeInvalid, "value is required")
			return
		}
		err = h.svc.UpdateServerSetting(r.Context(), key, *req.Value)
	case http.MethodDelete:
		err = h.svc.ResetServerSetting(r.Context(), key)
	default:
		writeMethodNotAllowed(w, http.MethodPut+", "+http.MethodDelete)
		return
	}
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
