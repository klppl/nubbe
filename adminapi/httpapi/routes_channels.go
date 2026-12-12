package httpapi

import "net/http"

// registerChannelRoutes registers the v1 JSON routes of the channels area.
// Channel names must be URL-escaped in paths ("#" is "%23").
func (h *handler) registerChannelRoutes(mux *http.ServeMux) {
	const channels = "/v1/users/{username}/networks/{id}/channels"
	mux.HandleFunc("GET "+channels, h.handleListChannels)
	mux.HandleFunc("POST "+channels, h.handleCreateChannel)
	mux.HandleFunc("GET "+channels+"/{name}", h.handleGetChannel)
	mux.HandleFunc("PATCH "+channels+"/{name}", h.handleUpdateChannel)
	mux.HandleFunc("DELETE "+channels+"/{name}", h.handleDeleteChannel)
}

func (h *handler) handleListChannels(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	chs, err := h.svc.ListChannels(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]ChannelStatus, len(chs))
	for i, ch := range chs {
		out[i] = FromChannelStatus(ch)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleCreateChannel(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req CreateChannelRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	p, err := req.ChannelParams.toAPI()
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if err := h.svc.CreateChannel(r.Context(), username, id, req.Name, p); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	ch, err := h.svc.GetChannel(r.Context(), username, id, req.Name)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, FromChannelStatus(*ch))
}

func (h *handler) handleGetChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	ch, err := h.svc.GetChannel(r.Context(), r.PathValue("username"), id, r.PathValue("name"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromChannelStatus(*ch))
}

func (h *handler) handleUpdateChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req ChannelParams
	if !decodeJSONBody(w, r, &req) {
		return
	}
	p, err := req.toAPI()
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if err := h.svc.UpdateChannel(r.Context(), r.PathValue("username"), id, r.PathValue("name"), p); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleDeleteChannel(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteChannel(r.Context(), r.PathValue("username"), id, r.PathValue("name")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
