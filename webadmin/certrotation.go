package webadmin

import (
	"fmt"
	"net/http"
	"net/url"
)

// registerCertRotationRoutes registers the staged client certificate
// actions of the network authentication page.
func (s *server) registerCertRotationRoutes() {
	s.mux.Handle("POST /users/{username}/networks/{id}/auth/cert/{action}", s.requireAuth(http.HandlerFunc(s.handleCertRotationPost)))
}

func (s *server) handleCertRotationPost(w http.ResponseWriter, r *http.Request) {
	id, ok := s.netAuthRouteID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}
	ctx, user := r.Context(), r.PathValue("username")
	var (
		flash string
		err   error
	)
	switch r.PathValue("action") {
	case "stage":
		_, err = s.svc.StageNetworkCert(ctx, user, id, r.PostForm.Get("key_type"), 0)
		flash = "Pending certificate generated: register its fingerprint, then activate it."
	case "import":
		pending := r.PostForm.Get("pending") == "on"
		_, err = s.svc.ImportNetworkCert(ctx, user, id, []byte(r.PostForm.Get("pem")), pending)
		flash = "Certificate imported and active."
		if pending {
			flash = "Certificate imported as pending: register its fingerprint, then activate it."
		}
	case "activate":
		_, err = s.svc.ActivateNetworkCert(ctx, user, id)
		flash = "Pending certificate activated; the previous one is now pending. Reconnect the network to use it."
	case "discard":
		err = s.svc.DiscardPendingNetworkCert(ctx, user, id)
		flash = "Pending certificate deleted."
	default:
		s.renderError(w, r, http.StatusNotFound, "Page not found.")
		return
	}
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.setFlash(r, flash, false)
	http.Redirect(w, r, s.url(fmt.Sprintf("/users/%s/networks/%d/auth", url.PathEscape(user), id)), http.StatusSeeOther)
}
