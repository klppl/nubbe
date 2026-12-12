package httpapi

import "net/http"

type serverSettingRequest struct {
	Value *string `json:"value"`
}

func (h *handler) handleServerSettings(w http.ResponseWriter, r *http.Request) {
	out, err := h.svc.GetServerSettings(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleServerSettingUpdate(w http.ResponseWriter, r *http.Request) {
	var req serverSettingRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if req.Value == nil {
		writeError(w, http.StatusBadRequest, CodeInvalid, "value is required")
		return
	}
	if err := h.svc.UpdateServerSetting(r.Context(), r.PathValue("key"), *req.Value); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleServerSettingReset(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.ResetServerSetting(r.Context(), r.PathValue("key")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
