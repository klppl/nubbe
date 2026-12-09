package webadmin

import (
	"net/http"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("history_usage", "templates/server_nav.html", "templates/history_usage.html")
}

type historyPage struct {
	basePageData
	Tab, Username, Expiry string
	Usage                 adminapi.HistoryUsage
}

func (s *server) handleHistoryUsage(w http.ResponseWriter, r *http.Request) {
	username := r.PathValue("username")
	nav := "server"
	if username != "" {
		if !canAccessUser(getAuthContext(r).user, username) {
			s.renderError(w, r, http.StatusForbidden, "You do not have permission to view this user's history usage.")
			return
		}
		nav = "account"
	}
	expiry := r.URL.Query().Get("expiry")
	usage, err := s.svc.HistoryUsage(r.Context(), username, expiry)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	data := historyPage{s.newBaseData(r, "History usage — Nubbe admin", nav), "history", username, expiry, usage}
	s.renderPage(w, http.StatusOK, "history_usage", data)
}
