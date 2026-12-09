package webadmin

import (
	"net/http"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("audit", "templates/server_nav.html", "templates/audit.html")
}

type auditPage struct {
	basePageData
	Tab     string
	Limit   int
	Entries []adminapi.AuditEntry
}

func (s *server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit := adminapi.DefaultAuditLimit
	if value := r.URL.Query().Get("limit"); value != "" {
		var err error
		limit, err = strconv.Atoi(value)
		if err != nil || limit <= 0 {
			s.handleServiceError(w, r, adminapi.InvalidError("audit limit must be between 1 and 1000"))
			return
		}
	}
	entries, err := s.svc.ListAudit(r.Context(), limit)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderPage(w, http.StatusOK, "audit", auditPage{s.newBaseData(r, "Audit log — Nubbe admin", "server"), "audit", limit, entries})
}
