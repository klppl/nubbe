package httpapi

import (
	"net/http"
)

type serverPluginLoadRequest struct {
	Name   string              `json:"name"`
	Config map[string][]string `json:"config"`
}

func (h *handler) handleServerPluginCatalog(w http.ResponseWriter, r *http.Request) {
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

func (h *handler) handleServerPluginUpdate(w http.ResponseWriter, r *http.Request) {
	var cfg map[string][]string
	if !decodeJSONBody(w, r, &cfg) {
		return
	}
	if err := h.svc.UpdateServerPluginConfig(r.Context(), r.PathValue("name"), cfg); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleServerPluginUnload(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.UnloadServerPlugin(r.Context(), r.PathValue("name")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
