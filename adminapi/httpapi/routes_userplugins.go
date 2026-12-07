package httpapi

import (
	"net/http"
	"strconv"
)

// registerUserPluginRoutes registers the v1 JSON routes of the userplugins area.
//
//	GET   /v1/users/{username}/plugins[?network=ID]
//	PUT   /v1/users/{username}/plugins/{name}/enabled[?network=ID]  {"enabled": true|false|null}
//	PATCH /v1/users/{username}/plugins/{name}/settings[?network=ID] {"key": "value", ...}
func (h *handler) registerUserPluginRoutes(mux *http.ServeMux) {
	plugins := "/v1/users/{username}/plugins"
	mux.HandleFunc(plugins, h.handleUserPlugins)
	mux.HandleFunc(plugins+"/{name}/enabled", h.handleUserPluginEnabled)
	mux.HandleFunc(plugins+"/{name}/settings", h.handleUserPluginSettings)
}

// pluginNetworkParam parses the optional network query parameter; 0 is the
// user-wide scope.
func pluginNetworkParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.URL.Query().Get("network")
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, CodeInvalid, "invalid network parameter")
		return 0, false
	}
	return id, true
}

func (h *handler) handleUserPlugins(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	networkID, ok := pluginNetworkParam(w, r)
	if !ok {
		return
	}
	plugins, err := h.svc.ListUserPlugins(r.Context(), r.PathValue("username"), networkID)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]UserPlugin, len(plugins))
	for i, p := range plugins {
		out[i] = FromUserPlugin(p)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleUserPluginEnabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		writeMethodNotAllowed(w, http.MethodPut)
		return
	}
	networkID, ok := pluginNetworkParam(w, r)
	if !ok {
		return
	}
	var req SetUserPluginEnabledRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if !req.Enabled.Set {
		writeError(w, http.StatusBadRequest, CodeInvalid, `"enabled" is required (true, false or null)`)
		return
	}
	err := h.svc.SetUserPluginEnabled(r.Context(), r.PathValue("username"), networkID, r.PathValue("name"), req.Enabled.Value)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleUserPluginSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPatch {
		writeMethodNotAllowed(w, http.MethodPatch)
		return
	}
	networkID, ok := pluginNetworkParam(w, r)
	if !ok {
		return
	}
	var values map[string]string
	if !decodeJSONBody(w, r, &values) {
		return
	}
	if len(values) == 0 {
		writeError(w, http.StatusBadRequest, CodeInvalid, "no settings given")
		return
	}
	err := h.svc.SetUserPluginSettings(r.Context(), r.PathValue("username"), networkID, r.PathValue("name"), values)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
