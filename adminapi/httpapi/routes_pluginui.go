package httpapi

import "net/http"

// registerPluginUIRoutes registers the v1 JSON routes of the pluginui area
// (plugin panels and actions):
//
//	GET  /v1/plugins/{name}/ui                                      server scope
//	POST /v1/plugins/{name}/actions/{action}                        {"key": "value", ...}
//	GET  /v1/users/{username}/plugins/{name}/ui[?network=ID]
//	POST /v1/users/{username}/plugins/{name}/actions/{action}[?network=ID]
//
// Actions respond with {"message": "..."}.
func (h *handler) registerPluginUIRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/plugins/{name}/ui", h.handlePluginUI)
	mux.HandleFunc("/v1/plugins/{name}/actions/{action}", h.handlePluginAction)
	mux.HandleFunc("/v1/users/{username}/plugins/{name}/ui", h.handlePluginUI)
	mux.HandleFunc("/v1/users/{username}/plugins/{name}/actions/{action}", h.handlePluginAction)
}

// pluginUIScope returns the username ("" for the server scope) and network
// ID of the request.
func pluginUIScope(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	username := r.PathValue("username")
	if username == "" {
		if r.URL.Query().Has("network") {
			writeError(w, http.StatusBadRequest, CodeInvalid, "the server scope has no network")
			return "", 0, false
		}
		return "", 0, true
	}
	networkID, ok := pluginNetworkParam(w, r)
	return username, networkID, ok
}

func (h *handler) handlePluginUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	username, networkID, ok := pluginUIScope(w, r)
	if !ok {
		return
	}
	ui, err := h.svc.GetPluginUI(r.Context(), username, networkID, r.PathValue("name"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromPluginUI(*ui))
}

func (h *handler) handlePluginAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	username, networkID, ok := pluginUIScope(w, r)
	if !ok {
		return
	}
	var values map[string]string
	if !decodeJSONBody(w, r, &values) {
		return
	}
	msg, err := h.svc.RunPluginAction(r.Context(), username, networkID, r.PathValue("name"), r.PathValue("action"), values)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, PluginActionResult{Message: msg})
}
