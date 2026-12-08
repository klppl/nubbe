package webadmin

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("uploads", "templates/server_nav.html", "templates/uploads.html")
}

type uploadsPage struct {
	basePageData
	Username string
	Usage    adminapi.UploadUsage
	Tab      string
}

func (s *server) handleUploads(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("username")
	if target != "" && !canAccessUser(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to view this user's uploads.")
		return
	}
	nav := "account"
	if target == "" {
		nav = "server"
	}
	usage, err := s.svc.Uploads(r.Context(), target)
	data := uploadsPage{s.newBaseData(r, "Uploads — Nubbe admin", nav), target, usage, "uploads"}
	if errors.Is(err, adminapi.ErrUploadsUnavailable) {
		data.Error = err.Error()
	} else if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.popFlash(r, &data.basePageData)
	s.renderPage(w, http.StatusOK, "uploads", data)
}

func (s *server) handleDeleteUpload(w http.ResponseWriter, r *http.Request) {
	target := r.PathValue("username")
	if !canAccessUser(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to delete this user's uploads.")
		return
	}
	if err := s.svc.DeleteUpload(r.Context(), target, r.PathValue("upload")); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.setFlash(r, "Upload deleted.", false)
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(target)+"/uploads"), http.StatusSeeOther)
}
