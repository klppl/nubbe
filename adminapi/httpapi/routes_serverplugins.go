package httpapi

import (
	"net/http"
)

type serverPluginLoadRequest struct {
	Name   string              `json:"name"`
	Config map[string][]string `json:"config"`
}

func (h *handler) handleServerPluginCatalog(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	out, err := h.svc.ListServerPlugins(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleServerPluginLoad(w http.ResponseWriter, r *http.Request) {
	var req serverPluginLoadRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if err := h.svc.LoadServerPlugin(r.Context(), req.Name, req.Config); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleServerPluginChange(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var err error
	switch r.Method {
	case http.MethodPut:
		var cfg map[string][]string
		if !decodeJSONBody(w, r, &cfg) {
			return
		}
		err = h.svc.UpdateServerPluginConfig(r.Context(), name, cfg)
	case http.MethodDelete:
		err = h.svc.UnloadServerPlugin(r.Context(), name)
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
