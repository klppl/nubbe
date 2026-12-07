package httpapi

import (
	"net/http"
	"strconv"
)

// registerChannelRoutes registers the v1 JSON routes of the channels area.
// Channel names must be URL-escaped in paths ("#" is "%23").
func (h *handler) registerChannelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/users/{username}/networks/{id}/channels", h.handleChannels)
	mux.HandleFunc("/v1/users/{username}/networks/{id}/channels/{name}", h.handleChannel)
}

func parseNetworkID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, CodeInvalid, "invalid network id")
		return 0, false
	}
	return id, true
}

func (h *handler) handleChannels(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		chs, err := h.svc.ListChannels(r.Context(), username, id)
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		out := make([]ChannelStatus, len(chs))
		for i, ch := range chs {
			out[i] = FromChannelStatus(ch)
		}
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost:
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
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (h *handler) handleChannel(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	name := r.PathValue("name")
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		ch, err := h.svc.GetChannel(r.Context(), username, id, name)
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, FromChannelStatus(*ch))
	case http.MethodPatch:
		var req ChannelParams
		if !decodeJSONBody(w, r, &req) {
			return
		}
		p, err := req.toAPI()
		if err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		if err := h.svc.UpdateChannel(r.Context(), username, id, name, p); err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodDelete:
		if err := h.svc.DeleteChannel(r.Context(), username, id, name); err != nil {
			h.writeServiceError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPatch, http.MethodDelete)
	}
}
