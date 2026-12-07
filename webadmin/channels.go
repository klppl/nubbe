package webadmin

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("channels", "templates/channels.html", "templates/channels_table.html")
	registerPage("channel_form", "templates/channel_form.html")
	registerFragment("channels_table", "templates/channels_table.html")
}

// registerChannelRoutes registers the web routes of the channels area.
func (s *server) registerChannelRoutes() {
	const base = "/users/{username}/networks/{id}/channels"
	s.mux.Handle("GET "+base, s.requireAuth(http.HandlerFunc(s.handleChannelsList)))
	s.mux.Handle("GET /fragments"+base, s.requireAuth(http.HandlerFunc(s.handleChannelsFragment)))
	s.mux.Handle("POST "+base, s.requireAuth(http.HandlerFunc(s.handleChannelCreatePost)))
	s.mux.Handle("GET "+base+"/{name}/edit", s.requireAuth(http.HandlerFunc(s.handleChannelEditGet)))
	s.mux.Handle("POST "+base+"/{name}/edit", s.requireAuth(http.HandlerFunc(s.handleChannelEditPost)))
	s.mux.Handle("POST "+base+"/{name}/delete", s.requireAuth(http.HandlerFunc(s.handleChannelDeletePost)))
	s.mux.Handle("POST "+base+"/{name}/detach", s.requireAuth(http.HandlerFunc(s.handleChannelDetachPost(true))))
	s.mux.Handle("POST "+base+"/{name}/attach", s.requireAuth(http.HandlerFunc(s.handleChannelDetachPost(false))))
}

// channelFilters lists the values accepted by the channel message filters.
var channelFilters = []string{"default", "none", "highlight", "message"}

type channelsPageData struct {
	basePageData
	TargetUser  string
	NetworkID   int64
	NetworkName string
	Connected   bool
	Channels    []adminapi.ChannelStatus
	// Add form values, kept when the form is re-rendered with an error.
	NewName string
}

type channelFormData struct {
	basePageData
	TargetUser    string
	NetworkID     int64
	NetworkName   string
	Name          string
	HasKey        bool
	Detached      bool
	RelayDetached string
	ReattachOn    string
	DetachOn      string
	DetachAfter   string
	Filters       []string
}

// channelTarget checks access to the network of a channel route and loads it.
// It writes an error response and returns nil on failure.
func (s *server) channelTarget(w http.ResponseWriter, r *http.Request) (string, *adminapi.NetworkStatus) {
	ac := getAuthContext(r)
	target := r.PathValue("username")
	if !canAccessUser(ac.user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to manage these channels.")
		return "", nil
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
		return "", nil
	}
	ns, err := s.svc.GetNetwork(r.Context(), target, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return "", nil
	}
	return target, ns
}

func networkLabel(ns *adminapi.NetworkStatus) string {
	if ns.Name != "" {
		return ns.Name
	}
	return fmt.Sprintf("#%d", ns.ID)
}

func channelsURL(target string, id int64) string {
	return fmt.Sprintf("/users/%s/networks/%d/channels", url.PathEscape(target), id)
}

func (s *server) navFor(r *http.Request, target string) string {
	if ac := getAuthContext(r); ac != nil && ac.user.Username == target {
		return "networks"
	}
	return "users"
}

func (s *server) loadChannelsData(w http.ResponseWriter, r *http.Request) *channelsPageData {
	target, ns := s.channelTarget(w, r)
	if ns == nil {
		return nil
	}
	chs, err := s.svc.ListChannels(r.Context(), target, ns.ID)
	if err != nil {
		s.handleServiceError(w, r, err)
		return nil
	}
	return &channelsPageData{
		basePageData: s.newBaseData(r, "Channels — Nubbe admin", s.navFor(r, target)),
		TargetUser:   target,
		NetworkID:    ns.ID,
		NetworkName:  networkLabel(ns),
		Connected:    ns.State == adminapi.Connected,
		Channels:     chs,
	}
}

func (s *server) handleChannelsList(w http.ResponseWriter, r *http.Request) {
	d := s.loadChannelsData(w, r)
	if d == nil {
		return
	}
	s.renderPage(w, http.StatusOK, "channels", d)
}

func (s *server) handleChannelsFragment(w http.ResponseWriter, r *http.Request) {
	d := s.loadChannelsData(w, r)
	if d == nil {
		return
	}
	s.renderFragment(w, http.StatusOK, "channels_table", d)
}

// parseDetachAfter parses the detach-after form field. Empty means 0.
func parseDetachAfter(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, adminapi.InvalidError(fmt.Sprintf("invalid detach-after duration %q (examples: 0, 300s, 22h30m)", raw))
	}
	return d, nil
}

func formatDetachAfter(d time.Duration) string {
	if d == 0 {
		return "0"
	}
	return d.String()
}

func (s *server) handleChannelCreatePost(w http.ResponseWriter, r *http.Request) {
	target, ns := s.channelTarget(w, r)
	if ns == nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	name := strings.TrimSpace(r.PostForm.Get("name"))
	key := r.PostForm.Get("key")
	detached := r.PostForm.Get("detached") == "on"
	p := adminapi.ChannelParams{Detached: &detached}
	if key != "" {
		p.Key = &key
	}

	if err := s.svc.CreateChannel(r.Context(), target, ns.ID, name, p); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			d := s.loadChannelsData(w, r)
			if d == nil {
				return
			}
			_, d.Error = mapServiceError(err)
			d.NewName = name
			s.renderPage(w, http.StatusBadRequest, "channels", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url(channelsURL(target, ns.ID)), http.StatusSeeOther)
}

func (s *server) handleChannelEditGet(w http.ResponseWriter, r *http.Request) {
	target, ns := s.channelTarget(w, r)
	if ns == nil {
		return
	}
	ch, err := s.svc.GetChannel(r.Context(), target, ns.ID, r.PathValue("name"))
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d := channelFormData{
		basePageData:  s.newBaseData(r, "Edit channel — Nubbe admin", s.navFor(r, target)),
		TargetUser:    target,
		NetworkID:     ns.ID,
		NetworkName:   networkLabel(ns),
		Name:          ch.Name,
		HasKey:        ch.Key != "",
		Detached:      ch.Detached,
		RelayDetached: ch.RelayDetached,
		ReattachOn:    ch.ReattachOn,
		DetachOn:      ch.DetachOn,
		DetachAfter:   formatDetachAfter(ch.DetachAfter),
		Filters:       channelFilters,
	}
	s.renderPage(w, http.StatusOK, "channel_form", d)
}

func (s *server) handleChannelEditPost(w http.ResponseWriter, r *http.Request) {
	target, ns := s.channelTarget(w, r)
	if ns == nil {
		return
	}
	name := r.PathValue("name")
	if err := r.ParseForm(); err != nil {
		s.renderError(w, r, http.StatusBadRequest, "Invalid form submission.")
		return
	}

	key := r.PostForm.Get("key")
	clearKey := r.PostForm.Get("clear_key") == "on"
	detached := r.PostForm.Get("detached") == "on"
	relayDetached := r.PostForm.Get("relay_detached")
	reattachOn := r.PostForm.Get("reattach_on")
	detachOn := r.PostForm.Get("detach_on")
	detachAfterRaw := r.PostForm.Get("detach_after")

	p := adminapi.ChannelParams{
		Detached:      &detached,
		RelayDetached: &relayDetached,
		ReattachOn:    &reattachOn,
		DetachOn:      &detachOn,
	}
	if clearKey {
		empty := ""
		p.Key = &empty
	} else if key != "" {
		p.Key = &key
	}

	detachAfter, err := parseDetachAfter(detachAfterRaw)
	if err == nil {
		p.DetachAfter = &detachAfter
		err = s.svc.UpdateChannel(r.Context(), target, ns.ID, name, p)
	}
	if err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			hasKey := false
			if ch, err := s.svc.GetChannel(r.Context(), target, ns.ID, name); err == nil {
				hasKey = ch.Key != ""
			}
			d := channelFormData{
				basePageData:  s.newBaseData(r, "Edit channel — Nubbe admin", s.navFor(r, target)),
				TargetUser:    target,
				NetworkID:     ns.ID,
				NetworkName:   networkLabel(ns),
				Name:          name,
				HasKey:        hasKey,
				Detached:      detached,
				RelayDetached: relayDetached,
				ReattachOn:    reattachOn,
				DetachOn:      detachOn,
				DetachAfter:   detachAfterRaw,
				Filters:       channelFilters,
			}
			_, d.Error = mapServiceError(err)
			s.renderPage(w, http.StatusBadRequest, "channel_form", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url(channelsURL(target, ns.ID)), http.StatusSeeOther)
}

func (s *server) handleChannelDeletePost(w http.ResponseWriter, r *http.Request) {
	target, ns := s.channelTarget(w, r)
	if ns == nil {
		return
	}
	if err := s.svc.DeleteChannel(r.Context(), target, ns.ID, r.PathValue("name")); err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url(channelsURL(target, ns.ID)), http.StatusSeeOther)
}

func (s *server) handleChannelDetachPost(detached bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		target, ns := s.channelTarget(w, r)
		if ns == nil {
			return
		}
		p := adminapi.ChannelParams{Detached: &detached}
		if err := s.svc.UpdateChannel(r.Context(), target, ns.ID, r.PathValue("name"), p); err != nil {
			s.handleServiceError(w, r, err)
			return
		}
		http.Redirect(w, r, s.url(channelsURL(target, ns.ID)), http.StatusSeeOther)
	}
}
