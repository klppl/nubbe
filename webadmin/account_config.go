package webadmin

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("account_config", "templates/account_config.html")
}

type accountConfigPage struct {
	basePageData
	Username       string
	Document       string
	IncludeSecrets bool
	Summary        *adminapi.AccountConfigSummary
}

func (s *server) authorizeConfig(w http.ResponseWriter, r *http.Request) bool {
	if !canAccessUser(getAuthContext(r).user, r.PathValue("username")) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to access this account's configuration.")
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	return true
}

func (s *server) handleAccountConfig(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeConfig(w, r) {
		return
	}
	s.renderAccountConfig(w, r, "", false, nil)
}

func (s *server) handleExportAccountConfig(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeConfig(w, r) {
		return
	}
	doc, err := s.svc.ExportAccountConfig(r.Context(), r.PathValue("username"), r.URL.Query().Get("include_secrets") == "true")
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="nubbe-config.json"`)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(doc); err != nil {
		s.logger.Warn("could not write account configuration download")
	}
}

func (s *server) handleImportAccountConfig(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeConfig(w, r) {
		return
	}
	stage := r.PathValue("stage")
	if stage != "preview" && stage != "apply" {
		http.NotFound(w, r)
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}
	raw := r.PostForm.Get("configuration")
	doc, err := adminapi.ReadAccountConfig(strings.NewReader(raw))
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	secrets := r.PostForm.Get("include_secrets") == "true"
	dryRun := stage == "preview"
	username := r.PathValue("username")
	sessionID := getAuthContext(r).session.ID
	canonical, err := json.Marshal(doc)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	if !dryRun && !s.sessions.checkAccountConfigPreview(sessionID, username, canonical, secrets, false) {
		s.renderError(w, r, http.StatusBadRequest, "Preview this configuration before applying it.")
		return
	}
	summary, err := s.svc.ImportAccountConfig(r.Context(), username, doc, adminapi.AccountConfigImportOptions{DryRun: dryRun, IncludeSecrets: secrets})
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	raw = ""
	if dryRun {
		if !s.sessions.checkAccountConfigPreview(sessionID, username, canonical, secrets, true) {
			s.redirectToLogin(w, r)
			return
		}
		raw = string(canonical)
	}
	s.renderAccountConfig(w, r, raw, secrets, &summary)
}

func (s *server) renderAccountConfig(w http.ResponseWriter, r *http.Request, raw string, secrets bool, summary *adminapi.AccountConfigSummary) {
	data := accountConfigPage{s.newBaseData(r, "Account configuration — Nubbe admin", "account"), r.PathValue("username"), raw, secrets, summary}
	s.renderPage(w, http.StatusOK, "account_config", data)
}
