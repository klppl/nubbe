package webadmin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

func init() {
	registerPage("traffic", "templates/traffic.html")
}

// registerInspectorRoutes registers the live traffic inspector: users see
// their own connections, administrators anyone's.
func (s *server) registerInspectorRoutes() {
	s.mux.Handle("GET /users/{username}/traffic", s.requireAuth(http.HandlerFunc(s.handleTrafficPage)))
	s.mux.Handle("GET /users/{username}/traffic/stream", s.requireAuth(http.HandlerFunc(s.handleTrafficStream)))
}

type trafficPageData struct {
	basePageData
	TargetUser string
	Networks   []adminapi.NetworkStatus
	NetworkID  int64
	StreamURL  string
}

func (s *server) trafficTarget(w http.ResponseWriter, r *http.Request) (string, int64, bool) {
	target := r.PathValue("username")
	if !canAccessUser(getAuthContext(r).user, target) {
		s.renderError(w, r, http.StatusForbidden, "You do not have permission to inspect this user's traffic.")
		return "", 0, false
	}
	var id int64
	if v := r.URL.Query().Get("network"); v != "" {
		var err error
		if id, err = strconv.ParseInt(v, 10, 64); err != nil {
			s.renderError(w, r, http.StatusBadRequest, "Invalid network ID.")
			return "", 0, false
		}
	}
	return target, id, true
}

func (s *server) handleTrafficPage(w http.ResponseWriter, r *http.Request) {
	target, id, ok := s.trafficTarget(w, r)
	if !ok {
		return
	}
	networks, err := s.svc.ListNetworks(r.Context(), target)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	stream := fmt.Sprintf("/users/%s/traffic/stream", url.PathEscape(target))
	if id != 0 {
		stream += "?network=" + strconv.FormatInt(id, 10)
	}
	d := trafficPageData{
		basePageData: s.newBaseData(r, "Traffic inspector — Nubbe admin", s.navFor(r, target)),
		TargetUser:   target,
		Networks:     networks,
		NetworkID:    id,
		StreamURL:    s.url(stream),
	}
	s.renderPage(w, http.StatusOK, "traffic", d)
}

// handleTrafficStream sends traffic as server-sent events, one JSON
// adminapi.TrafficLine per "line" event.
func (s *server) handleTrafficStream(w http.ResponseWriter, r *http.Request) {
	target, id, ok := s.trafficTarget(w, r)
	if !ok {
		return
	}
	lines, err := s.svc.InspectTraffic(r.Context(), target, id)
	if err != nil {
		s.handleServiceError(w, r, err)
		return
	}
	rc := http.NewResponseController(w)
	// The web listener's write timeout would end the stream.
	_ = rc.SetWriteDeadline(time.Time{})
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	// Tell the browser not to reconnect quickly once the server ends the
	// stream (after adminapi.MaxInspectorDuration).
	fmt.Fprint(w, "retry: 600000\n: connected\n\n")
	_ = rc.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				fmt.Fprint(w, "event: end\ndata: {}\n\n")
				_ = rc.Flush()
				return
			}
			b, err := json.Marshal(line)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: line\ndata: %s\n\n", b); err != nil {
				return
			}
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}
