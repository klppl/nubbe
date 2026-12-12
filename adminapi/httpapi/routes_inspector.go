package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

// GET /v1/users/{username}/traffic[?network=ID] streams redacted IRC
// traffic as newline-delimited JSON (adminapi.TrafficLine), until the client
// disconnects.
func (h *handler) registerInspectorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/users/{username}/traffic", h.handleTraffic)
}

func (h *handler) handleTraffic(w http.ResponseWriter, r *http.Request) {
	var networkID int64
	if s := r.URL.Query().Get("network"); s != "" {
		id, err := strconv.ParseInt(s, 10, 64)
		if err != nil || id <= 0 {
			writeError(w, http.StatusBadRequest, CodeInvalid, "invalid network id")
			return
		}
		networkID = id
	}
	lines, err := h.svc.InspectTraffic(r.Context(), r.PathValue("username"), networkID)
	if err != nil {
		h.writeServiceError(w, r, err)
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = rc.Flush()
	enc := json.NewEncoder(w)
	for line := range lines {
		if err := enc.Encode(line); err != nil {
			return
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

func (c *Client) InspectTraffic(ctx context.Context, username string, networkID int64) (<-chan adminapi.TrafficLine, error) {
	path := c.baseURL + "/v1/users/" + url.PathEscape(username) + "/traffic"
	if networkID != 0 {
		path += "?network=" + strconv.FormatInt(networkID, 10)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/x-ndjson")
	// A stream has no overall timeout: it ends with ctx.
	stream := &http.Client{Transport: c.httpClient.Transport}
	resp, err := stream.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		var er ErrorResponse
		if json.Unmarshal(data, &er) == nil && er.Error != "" {
			return nil, &APIError{StatusCode: resp.StatusCode, Code: er.Code, Message: er.Error}
		}
		return nil, &APIError{StatusCode: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	}
	out := make(chan adminapi.TrafficLine)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var line adminapi.TrafficLine
			if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
				line = adminapi.TrafficLine{Time: time.Now(), Line: fmt.Sprintf("<invalid line: %v>", err)}
			}
			select {
			case out <- line:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}
