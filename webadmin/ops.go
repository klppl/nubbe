package webadmin

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("server_info", "templates/server_nav.html", "templates/server_info.html")
	registerPage("server_plugins", "templates/server_nav.html", "templates/server_plugins.html")
	registerPage("server_traffic", "templates/server_nav.html", "templates/server_traffic.html", "templates/server_traffic_fragment.html")
	registerPage("server_broadcast", "templates/server_nav.html", "templates/server_broadcast.html")
	registerFragment("server_traffic_fragment", "templates/server_traffic_fragment.html")
}

// registerOpsRoutes registers the web routes of the ops area. All routes under
// /server are restricted to administrators.
func (s *server) registerOpsRoutes() {
	s.mux.Handle("GET /server", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerInfo))))
	s.mux.Handle("GET /server/plugins", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerPlugins))))
	s.mux.Handle("POST /server/plugins", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerPluginsPost))))
	s.mux.Handle("POST /server/settings/{key}", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerSettingPost))))
	s.mux.Handle("GET /server/traffic", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerTraffic))))
	s.mux.Handle("GET /fragments/server/traffic", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerTrafficFragment))))
	s.mux.Handle("GET /server/broadcast", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerBroadcastGet))))
	s.mux.Handle("POST /server/broadcast", s.requireAuth(s.requireAdmin(http.HandlerFunc(s.handleServerBroadcastPost))))
}

type serverInfoPageData struct {
	basePageData
	Tab      string
	Info     *adminapi.ServerInfo
	Settings []adminapi.ServerSetting
}

func (s *server) handleServerInfo(w http.ResponseWriter, r *http.Request) {
	info, err := s.svc.ServerInfo(r.Context())
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	settings, err := s.svc.GetServerSettings(r.Context())
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	d := serverInfoPageData{
		basePageData: s.newBaseData(r, "Server info — Nubbe admin", "server"),
		Tab:          "info",
		Info:         info,
		Settings:     settings,
	}
	if r.URL.Query().Get("saved") == "1" {
		d.Flash = "Server setting saved."
	}
	s.renderPage(w, http.StatusOK, "server_info", d)
}

func (s *server) handleServerSettingPost(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("key")
	var err error
	switch r.PostForm.Get("action") {
	case "reset":
		err = s.svc.ResetServerSetting(r.Context(), key)
	case "save":
		if !r.PostForm.Has("value") {
			err = adminapi.InvalidError("value is required")
		} else {
			err = s.svc.UpdateServerSetting(r.Context(), key, r.PostForm.Get("value"))
		}
	default:
		err = adminapi.InvalidError("unknown action")
	}
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/server?saved=1"), http.StatusSeeOther)
}

type trafficRow struct {
	Username        string
	NetworkID       int64
	NetworkName     string
	BytesIn         uint64
	BytesOut        uint64
	BytesInHuman    string
	BytesOutHuman   string
	BytesTotalHuman string
	MessagesIn      uint64
	MessagesOut     uint64
	Since           time.Time
}

type trafficUserTotal struct {
	Username        string
	Networks        int
	BytesIn         uint64
	BytesOut        uint64
	BytesInHuman    string
	BytesOutHuman   string
	BytesTotalHuman string
	MessagesIn      uint64
	MessagesOut     uint64
}

type serverTrafficPageData struct {
	basePageData
	Tab           string
	FilterUser    string
	Usernames     []string
	Rows          []trafficRow
	UserTotals    []trafficUserTotal
	TotalInHuman  string
	TotalOutHuman string
	TotalAllHuman string
	TotalMsgsIn   uint64
	TotalMsgsOut  uint64
}

func (s *server) loadTrafficData(r *http.Request) (*serverTrafficPageData, error) {
	filterUser := strings.TrimSpace(r.URL.Query().Get("username"))

	stats, err := s.svc.Traffic(r.Context(), filterUser)
	if err != nil {
		return nil, err
	}

	users, err := s.svc.ListUsers(r.Context())
	if err != nil {
		return nil, err
	}
	usernames := make([]string, 0, len(users))
	for _, u := range users {
		usernames = append(usernames, u.Username)
	}
	slices.Sort(usernames)

	rows := make([]trafficRow, 0, len(stats))
	userMap := make(map[string]*trafficUserTotal)
	var totalIn, totalOut, totalMsgsIn, totalMsgsOut uint64

	for _, ts := range stats {
		rows = append(rows, trafficRow{
			Username:        ts.Username,
			NetworkID:       ts.NetworkID,
			NetworkName:     ts.NetworkName,
			BytesIn:         ts.BytesIn,
			BytesOut:        ts.BytesOut,
			BytesInHuman:    formatBytes(ts.BytesIn),
			BytesOutHuman:   formatBytes(ts.BytesOut),
			BytesTotalHuman: formatBytes(ts.BytesIn + ts.BytesOut),
			MessagesIn:      ts.MessagesIn,
			MessagesOut:     ts.MessagesOut,
			Since:           ts.Since,
		})

		ut := userMap[ts.Username]
		if ut == nil {
			ut = &trafficUserTotal{Username: ts.Username}
			userMap[ts.Username] = ut
		}
		ut.Networks++
		ut.BytesIn += ts.BytesIn
		ut.BytesOut += ts.BytesOut
		ut.MessagesIn += ts.MessagesIn
		ut.MessagesOut += ts.MessagesOut

		totalIn += ts.BytesIn
		totalOut += ts.BytesOut
		totalMsgsIn += ts.MessagesIn
		totalMsgsOut += ts.MessagesOut
	}

	userTotals := make([]trafficUserTotal, 0, len(userMap))
	for _, ut := range userMap {
		ut.BytesInHuman = formatBytes(ut.BytesIn)
		ut.BytesOutHuman = formatBytes(ut.BytesOut)
		ut.BytesTotalHuman = formatBytes(ut.BytesIn + ut.BytesOut)
		userTotals = append(userTotals, *ut)
	}
	slices.SortFunc(userTotals, func(a, b trafficUserTotal) int {
		return strings.Compare(a.Username, b.Username)
	})

	return &serverTrafficPageData{
		basePageData:  s.newBaseData(r, "Traffic — Nubbe admin", "server"),
		Tab:           "traffic",
		FilterUser:    filterUser,
		Usernames:     usernames,
		Rows:          rows,
		UserTotals:    userTotals,
		TotalInHuman:  formatBytes(totalIn),
		TotalOutHuman: formatBytes(totalOut),
		TotalAllHuman: formatBytes(totalIn + totalOut),
		TotalMsgsIn:   totalMsgsIn,
		TotalMsgsOut:  totalMsgsOut,
	}, nil
}

func (s *server) handleServerTraffic(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadTrafficData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderPage(w, http.StatusOK, "server_traffic", d)
}

func (s *server) handleServerTrafficFragment(w http.ResponseWriter, r *http.Request) {
	d, err := s.loadTrafficData(r)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	s.renderFragment(w, http.StatusOK, "server_traffic_fragment", d)
}

type serverBroadcastPageData struct {
	basePageData
	Tab  string
	Text string
}

func (s *server) handleServerBroadcastGet(w http.ResponseWriter, r *http.Request) {
	d := serverBroadcastPageData{
		basePageData: s.newBaseData(r, "Broadcast — Nubbe admin", "server"),
		Tab:          "broadcast",
	}
	if r.URL.Query().Get("sent") == "1" {
		d.Flash = "Broadcast notice sent to all connected clients."
	}
	s.renderPage(w, http.StatusOK, "server_broadcast", d)
}

func (s *server) handleServerBroadcastPost(w http.ResponseWriter, r *http.Request) {
	text := r.PostForm.Get("text")
	if err := s.svc.Broadcast(r.Context(), text); err != nil {
		if errors.Is(err, adminapi.ErrInvalid) {
			d := serverBroadcastPageData{
				basePageData: s.newBaseData(r, "Broadcast — Nubbe admin", "server"),
				Tab:          "broadcast",
				Text:         text,
			}
			d.Error = err.Error()
			s.renderPage(w, http.StatusBadRequest, "server_broadcast", d)
			return
		}
		s.handleServiceError(w, r, err)
		return
	}
	http.Redirect(w, r, s.url("/server/broadcast?sent=1"), http.StatusSeeOther)
}

func formatBytes(b uint64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
		tib = 1024 * gib
	)
	switch {
	case b >= tib:
		return fmt.Sprintf("%.1f TiB", float64(b)/float64(tib))
	case b >= gib:
		return fmt.Sprintf("%.1f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.1f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
