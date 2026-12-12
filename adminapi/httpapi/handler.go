package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

// MaxBodyBytes caps JSON request bodies accepted by the handler (1 MiB).
const MaxBodyBytes = 1 << 20

type handler struct {
	svc    adminapi.Service
	logger *slog.Logger
}

// NewHandler returns an http.Handler serving the v1 JSON administration API
// backed by svc.
//
// SECURITY: The returned handler trusts every caller as a full administrator
// and performs NO authentication or authorization. It MUST only be served over
// a Unix domain socket protected by file permissions (e.g. mode 0600) and MUST
// NEVER be exposed on a TCP listener.
func NewHandler(svc adminapi.Service, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	h := &handler{svc: svc, logger: logger}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", h.handleStatus)
	mux.HandleFunc("POST /v1/authenticate", h.handleAuthenticate)
	mux.HandleFunc("GET /v1/users", h.handleListUsers)
	mux.HandleFunc("POST /v1/users", h.handleCreateUser)
	mux.HandleFunc("GET /v1/users/{username}", h.handleGetUser)
	mux.HandleFunc("PATCH /v1/users/{username}", h.handleUpdateUser)
	mux.HandleFunc("DELETE /v1/users/{username}", h.handleDeleteUser)
	mux.HandleFunc("GET /v1/users/{username}/sessions", h.handleSessions)
	mux.HandleFunc("DELETE /v1/users/{username}/sessions/{session}", h.handleRevokeSessions)
	mux.HandleFunc("GET /v1/users/{username}/config", h.handleExportAccountConfig)
	mux.HandleFunc("POST /v1/users/{username}/config", h.handleImportAccountConfig)
	mux.HandleFunc("GET /v1/users/{username}/app-passwords", h.handleAppPasswords)
	mux.HandleFunc("POST /v1/users/{username}/app-passwords", h.handleCreateAppPassword)
	mux.HandleFunc("DELETE /v1/users/{username}/app-passwords/{id}", h.handleRevokeAppPassword)
	mux.HandleFunc("DELETE /v1/users/{username}/browser-totp", h.handleResetBrowserTOTP)
	mux.HandleFunc("GET /v1/server/audit", h.handleAudit)
	mux.HandleFunc("GET /v1/server/history-usage", h.handleHistoryUsage)
	mux.HandleFunc("GET /v1/users/{username}/history-usage", h.handleHistoryUsage)
	mux.HandleFunc("GET /v1/server/uploads", h.handleUploads)
	mux.HandleFunc("GET /v1/users/{username}/uploads", h.handleUploads)
	mux.HandleFunc("DELETE /v1/users/{username}/uploads/{upload}", h.handleDeleteUpload)
	mux.HandleFunc("GET /v1/users/{username}/networks", h.handleListNetworks)
	mux.HandleFunc("POST /v1/users/{username}/networks", h.handleCreateNetwork)
	mux.HandleFunc("GET /v1/users/{username}/networks/{id}", h.handleGetNetwork)
	mux.HandleFunc("PATCH /v1/users/{username}/networks/{id}", h.handleUpdateNetwork)
	mux.HandleFunc("DELETE /v1/users/{username}/networks/{id}", h.handleDeleteNetwork)
	mux.HandleFunc("GET /v1/logs", h.handleLogs)
	h.registerChannelRoutes(mux)
	h.registerNetAuthRoutes(mux)
	h.registerPerformRoutes(mux)
	h.registerOpsRoutes(mux)
	h.registerUserPluginRoutes(mux)
	h.registerPluginUIRoutes(mux)
	h.registerHistoryRoutes(mux)
	h.registerInspectorRoutes(mux)
	h.registerCertRotationRoutes(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if adminapi.AuditActorFromContext(r.Context()).Surface == "" {
			r = r.WithContext(adminapi.WithAuditActor(r.Context(), adminapi.AuditActor{Surface: "unix", Name: "operator"}))
		}
		if _, pattern := mux.Handler(r); pattern == "" {
			probe := &muxErrorProbe{header: make(http.Header)}
			mux.ServeHTTP(probe, r)
			if probe.code == http.StatusMethodNotAllowed {
				if allow := probe.header.Get("Allow"); allow != "" {
					w.Header().Set("Allow", allow)
				}
				writeError(w, http.StatusMethodNotAllowed, CodeInvalid, "method not allowed")
				return
			}
			writeError(w, http.StatusNotFound, CodeNotFound, "not found")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

type muxErrorProbe struct {
	header http.Header
	code   int
}

func (p *muxErrorProbe) Header() http.Header         { return p.header }
func (p *muxErrorProbe) Write(b []byte) (int, error) { return len(b), nil }
func (p *muxErrorProbe) WriteHeader(code int)        { p.code = code }

func parsePositiveID(w http.ResponseWriter, r *http.Request, msg string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, CodeInvalid, msg)
		return 0, false
	}
	return id, true
}

func parseNetworkID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	return parsePositiveID(w, r, "invalid network id")
}

func (h *handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.ServerStatus(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromServerStatus(*st))
}

func (h *handler) handleAuthenticate(w http.ResponseWriter, r *http.Request) {
	var req AuthenticateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if service, ok := h.svc.(interface {
		AuthenticateAppPassword(context.Context, string, string) (*adminapi.User, error)
	}); ok {
		u, err := service.AuthenticateAppPassword(r.Context(), req.Username, req.Password)
		if err == nil {
			writeJSON(w, http.StatusOK, FromUser(*u))
			return
		}
		if !errors.Is(err, adminapi.ErrUnauthorized) {
			h.writeServiceError(w, r, err)
			return
		}
	}
	u, err := h.svc.Authenticate(r.Context(), req.Username, req.Password)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromUser(*u))
}

func (h *handler) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := h.svc.ListUsers(r.Context())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]UserStatus, len(users))
	for i, u := range users {
		out[i] = FromUserStatus(u)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req CreateUserRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	u, err := h.svc.CreateUser(r.Context(), req.Username, req.Params.toAPI())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, FromUser(*u))
}

func (h *handler) handleGetUser(w http.ResponseWriter, r *http.Request) {
	st, err := h.svc.GetUser(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromUserStatus(*st))
}

func (h *handler) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	var req UserParams
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if err := h.svc.UpdateUser(r.Context(), r.PathValue("username"), req.toAPI()); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteUser(r.Context(), r.PathValue("username")); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleListNetworks(w http.ResponseWriter, r *http.Request) {
	nets, err := h.svc.ListNetworks(r.Context(), r.PathValue("username"))
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]NetworkStatus, len(nets))
	for i, n := range nets {
		out[i] = FromNetworkStatus(n)
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) handleCreateNetwork(w http.ResponseWriter, r *http.Request) {
	var req NetworkParams
	if !decodeJSONBody(w, r, &req) {
		return
	}
	net, err := h.svc.CreateNetwork(r.Context(), r.PathValue("username"), req.toAPI())
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, FromNetwork(*net))
}

func (h *handler) handleGetNetwork(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	net, err := h.svc.GetNetwork(r.Context(), r.PathValue("username"), id)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, FromNetworkStatus(*net))
}

func (h *handler) handleUpdateNetwork(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	var req NetworkParams
	if !decodeJSONBody(w, r, &req) {
		return
	}
	if err := h.svc.UpdateNetwork(r.Context(), r.PathValue("username"), id, req.toAPI()); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleDeleteNetwork(w http.ResponseWriter, r *http.Request) {
	id, ok := parseNetworkID(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteNetwork(r.Context(), r.PathValue("username"), id); err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *handler) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	var limit int
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 0 {
			writeError(w, http.StatusBadRequest, CodeInvalid, "invalid limit parameter")
			return
		}
		limit = n
	}

	minLevel := slog.LevelInfo
	if raw := q.Get("level"); raw != "" {
		lvl, err := parseLogLevel(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, CodeInvalid, err.Error())
			return
		}
		minLevel = lvl
	}

	recs, err := h.svc.RecentLogs(r.Context(), limit, minLevel)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	out := make([]LogRecord, len(recs))
	for i, rec := range recs {
		out[i] = FromLogRecord(rec)
	}
	writeJSON(w, http.StatusOK, out)
}

func parseLogLevel(s string) (slog.Level, error) {
	if strings.EqualFold(s, "warning") {
		return slog.LevelWarn, nil
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(s)); err != nil {
		return 0, fmt.Errorf("invalid level parameter %q", s)
	}
	return lvl, nil
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	ct := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, CodeInvalid, "Content-Type must be application/json")
		return false
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		switch {
		case errors.As(err, &maxErr):
			writeError(w, http.StatusRequestEntityTooLarge, CodeInvalid, "request body too large")
		case errors.Is(err, io.EOF):
			writeError(w, http.StatusBadRequest, CodeInvalid, "empty request body")
		default:
			writeError(w, http.StatusBadRequest, CodeInvalid, "invalid JSON: "+err.Error())
		}
		return false
	}

	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, CodeInvalid, "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, CodeInvalid, "request body must contain a single JSON value")
		}
		return false
	}
	return true
}

// ServiceErrorStatus maps an adminapi service error to its HTTP status code
// and machine-readable error code.
func ServiceErrorStatus(err error) (status int, code string) {
	switch {
	case errors.Is(err, adminapi.ErrNotFound):
		return http.StatusNotFound, CodeNotFound
	case errors.Is(err, adminapi.ErrForbidden):
		// Checked before ErrInvalid because policy errors may unwrap to both.
		return http.StatusForbidden, CodeForbidden
	case errors.Is(err, adminapi.ErrInvalid):
		return http.StatusBadRequest, CodeInvalid
	case errors.Is(err, adminapi.ErrUnauthorized):
		return http.StatusUnauthorized, CodeUnauthorized
	case errors.Is(err, adminapi.ErrNotImplemented):
		return http.StatusNotImplemented, CodeNotImplemented
	default:
		return http.StatusInternalServerError, CodeInternal
	}
}

func (h *handler) writeServiceError(w http.ResponseWriter, r *http.Request, err error) {
	status, code := ServiceErrorStatus(err)
	if status == http.StatusInternalServerError {
		h.logger.Error("admin API request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, status, code, "internal server error")
		return
	}
	writeError(w, status, code, err.Error())
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg, Code: code})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal server error","code":"internal"}` + "\n"))
		return
	}
	b = append(b, '\n')
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
