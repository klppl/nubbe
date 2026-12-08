package httpapi

import (
	"net/http"

	"github.com/klppl/nubbe/adminapi"
)

// ConnectCommandEditRequest is the JSON body for POST .../connect-commands.
type ConnectCommandEditRequest struct {
	Action   adminapi.ConnectCommandAction `json:"action"`
	Command  string                        `json:"command,omitempty"`
	Index    *int                          `json:"index,omitempty"`
	ToIndex  int                           `json:"to_index,omitempty"`
	Commands []string                      `json:"commands,omitempty"`
}

// ConnectCommandsResponse is returned by POST .../connect-commands.
type ConnectCommandsResponse struct {
	ConnectCommandsRedacted []string `json:"connect_commands_redacted"`
}

func (h *handler) registerPerformRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/v1/users/{username}/networks/{id}/connect-commands", h.handleConnectCommands)
}

func (h *handler) handleConnectCommands(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	id, ok := netAuthID(w, r)
	if !ok {
		return
	}
	var req ConnectCommandEditRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	edit := adminapi.ConnectCommandEdit{
		Action:   req.Action,
		Command:  req.Command,
		Index:    req.Index,
		ToIndex:  req.ToIndex,
		Commands: req.Commands,
	}
	redacted, err := h.svc.EditConnectCommands(r.Context(), r.PathValue("username"), id, edit)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	if redacted == nil {
		redacted = []string{}
	}
	writeJSON(w, http.StatusOK, ConnectCommandsResponse{ConnectCommandsRedacted: redacted})
}
