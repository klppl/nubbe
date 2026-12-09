package webadmin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("netauth", "templates/netauth.html")
	registerPage("devices", "templates/devices.html")
}

func (s *server) registerNetAuthRoutes() {
	network := "/users/{username}/networks/{id}"
	s.mux.Handle("GET "+network+"/auth", s.requireAuth(http.HandlerFunc(s.handleNetAuthPage)))
	s.mux.Handle("POST "+network+"/auth/{action}", s.requireAuth(http.HandlerFunc(s.handleNetAuthPost)))
	s.mux.Handle("POST "+network+"/reconnect", s.requireAuth(http.HandlerFunc(s.handleReconnectPost)))
	s.mux.Handle("GET /users/{username}/devices", s.requireAuth(http.HandlerFunc(s.handleDevicesPage)))
	s.mux.Handle("POST /users/{username}/devices/{id}/delete", s.requireAuth(http.HandlerFunc(s.handleDeviceDeletePost)))
}

type netAuthPageData struct {
	basePageData
	TargetUser   string
	NetworkID    int64
	SASL         *adminapi.SASLStatus
	Fingerprints *adminapi.CertFingerprints
	Certs        *adminapi.NetworkCerts // see certrotation.go
}

type devicesPageData struct {
	basePageData
	TargetUser string
	Devices    []adminapi.DeviceCertificate
}

func (s *server) authorizeNetAuth(w http.ResponseWriter, r *http.Request) bool {
	if !canAccessUser(getAuthContext(r).user, r.PathValue("username")) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage this account.")
		return false
	}
	return true
}

func (s *server) netAuthRouteID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	if !s.authorizeNetAuth(w, r) {
		return 0, false
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.renderError(w, r, http.StatusBadRequest, "Invalid ID.")
		return 0, false
	}
	return id, true
}

func (s *server) handleNetAuthPage(w http.ResponseWriter, r *http.Request) {
	id, ok := s.netAuthRouteID(w, r)
	if !ok {
		return
	}
	ctx, user := r.Context(), r.PathValue("username")
	status, err := s.svc.GetNetworkSASL(ctx, user, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	data := netAuthPageData{
		basePageData: s.newBaseData(r, "Network authentication — Nubbe admin", "networks"),
		TargetUser:   user, NetworkID: id, SASL: status,
	}
	if status.HasCert {
		data.Fingerprints, err = s.svc.NetworkCertFingerprints(ctx, user, id)
		if err != nil && !errors.Is(err, adminapi.ErrNotFound) {
			s.handleServiceError(w, r, err)
			return
		}
	}
	if data.Certs, err = s.svc.NetworkCerts(ctx, user, id); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.popFlash(r, &data.basePageData)
	s.renderPage(w, http.StatusOK, "netauth", data)
}

func (s *server) handleNetAuthPost(w http.ResponseWriter, r *http.Request) {
	id, ok := s.netAuthRouteID(w, r)
	if !ok {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}
	ctx, user := r.Context(), r.PathValue("username")
	var err error
	switch r.PathValue("action") {
	case "set-plain":
		username, password := r.PostForm.Get("username"), r.PostForm.Get("password")
		if username == "" || password == "" {
			s.renderError(w, r, http.StatusBadRequest, "SASL username and password are required.")
			return
		}
		mechanism := r.PostForm.Get("mechanism")
		if mechanism == "" {
			mechanism = "PLAIN"
		}
		err = s.svc.SetNetworkSASLPassword(ctx, user, id, mechanism, username, password)
	case "reset":
		err = s.svc.ResetNetworkSASL(ctx, user, id)
	case "generate":
		_, err = s.svc.GenerateNetworkCert(ctx, user, id, r.PostForm.Get("key_type"), 0)
	default:
		s.renderError(w, r, http.StatusNotFound, "Page not found.")
		return
	}
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url(fmt.Sprintf("/users/%s/networks/%d/auth", url.PathEscape(user), id)), http.StatusSeeOther)
}

func (s *server) handleReconnectPost(w http.ResponseWriter, r *http.Request) {
	id, ok := s.netAuthRouteID(w, r)
	if !ok {
		return
	}
	user := r.PathValue("username")
	if err := s.svc.ReconnectNetwork(r.Context(), user, id); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(user)+"/networks"), http.StatusSeeOther)
}

func (s *server) handleDevicesPage(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeNetAuth(w, r) {
		return
	}
	user := r.PathValue("username")
	certs, err := s.svc.ListDeviceCertificates(r.Context(), user)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderPage(w, http.StatusOK, "devices", devicesPageData{
		basePageData: s.newBaseData(r, "Device certificates — Nubbe admin", "account"),
		TargetUser:   user, Devices: certs,
	})
}

func (s *server) handleDeviceDeletePost(w http.ResponseWriter, r *http.Request) {
	id, ok := s.netAuthRouteID(w, r)
	if !ok {
		return
	}
	user := r.PathValue("username")
	if err := s.svc.DeleteDeviceCertificate(r.Context(), user, id); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/users/"+url.PathEscape(user)+"/devices"), http.StatusSeeOther)
}
