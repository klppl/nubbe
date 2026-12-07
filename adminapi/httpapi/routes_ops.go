package httpapi

import "net/http"

// registerOpsRoutes registers the v1 JSON routes of the ops area.
func (h *handler) registerOpsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/server/info", h.handleServerInfo)
	mux.HandleFunc("/v1/server/plugins", h.handleServerPlugins)
	mux.HandleFunc("GET /v1/server/plugins/catalog", h.handleServerPluginCatalog)
	mux.HandleFunc("PUT /v1/server/plugins/{name}", h.handleServerPluginChange)
	mux.HandleFunc("DELETE /v1/server/plugins/{name}", h.handleServerPluginChange)
	mux.HandleFunc("/v1/server/settings", h.handleServerSettings)
	mux.HandleFunc("/v1/server/settings/{key}", h.handleServerSetting)
	mux.HandleFunc("/v1/server/traffic", h.handleServerTraffic)
	mux.HandleFunc("/v1/server/broadcast", h.handleServerBroadcast)
}

func (h *handler) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	info, err := h.svc.ServerInfo(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromServerInfo(info))
}

func (h *handler) handleServerPlugins(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		h.handleServerPluginLoad(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	plugins, err := h.svc.ListPlugins(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]PluginInfo, len(plugins))
	for i, p := range plugins {
		out[i] = FromPluginInfo(p)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleServerTraffic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	username := r.URL.Query().Get("username")
	stats, err := h.svc.Traffic(r.Context(), username)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]TrafficStats, len(stats))
	for i, ts := range stats {
		out[i] = FromTrafficStats(ts)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleServerBroadcast(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	var req BroadcastRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if err := h.svc.Broadcast(r.Context(), req.Text); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
