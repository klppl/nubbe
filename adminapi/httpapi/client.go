package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/klppl/nubbe/adminapi"
)

const maxResponseBytes = 16 << 20

// APIError is returned by Client when the server responds with an HTTP error.
// Unwrap maps known error codes to the corresponding adminapi sentinel errors
// so errors.Is works transparently.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return e.Code
	}
	return http.StatusText(e.StatusCode)
}

func (e *APIError) Unwrap() error {
	switch e.Code {
	case CodeNotFound:
		return adminapi.ErrNotFound
	case CodeInvalid:
		return adminapi.ErrInvalid
	case CodeForbidden:
		return adminapi.ErrForbidden
	case CodeUnauthorized:
		return adminapi.ErrUnauthorized
	case CodeNotImplemented:
		return adminapi.ErrNotImplemented
	default:
		return nil
	}
}

// Client implements adminapi.Service over HTTP on a Unix domain socket.
type Client struct {
	httpClient *http.Client
	baseURL    string
}

var _ adminapi.Service = (*Client)(nil)

// NewClient returns a Client that connects to the Unix domain socket at
// socketPath.
func NewClient(socketPath string) *Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		IdleConnTimeout: 30 * time.Second,
	}
	return &Client{
		httpClient: &http.Client{
			Transport: transport,
			Timeout:   30 * time.Second,
		},
		baseURL: "http://unix",
	}
}

// CloseIdleConnections closes any idle connections kept by the underlying HTTP
// transport.
func (c *Client) CloseIdleConnections() {
	c.httpClient.CloseIdleConnections()
}

func (c *Client) Authenticate(ctx context.Context, username, password string) (*adminapi.User, error) {
	var dto User
	err := c.do(ctx, http.MethodPost, "/v1/authenticate", AuthenticateRequest{
		Username: username,
		Password: password,
	}, &dto)
	if err != nil {
		return nil, err
	}
	u := dto.toAPI()
	return &u, nil
}

func (c *Client) ServerStatus(ctx context.Context) (*adminapi.ServerStatus, error) {
	var dto ServerStatus
	if err := c.do(ctx, http.MethodGet, "/v1/status", nil, &dto); err != nil {
		return nil, err
	}
	st := dto.toAPI()
	return &st, nil
}

func (c *Client) ListUsers(ctx context.Context) ([]adminapi.UserStatus, error) {
	var dtos []UserStatus
	if err := c.do(ctx, http.MethodGet, "/v1/users", nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.UserStatus, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) GetUser(ctx context.Context, username string) (*adminapi.UserStatus, error) {
	var dto UserStatus
	if err := c.do(ctx, http.MethodGet, "/v1/users/"+url.PathEscape(username), nil, &dto); err != nil {
		return nil, err
	}
	st := dto.toAPI()
	return &st, nil
}

func (c *Client) CreateUser(ctx context.Context, username string, p adminapi.UserParams) (*adminapi.User, error) {
	var dto User
	req := CreateUserRequest{
		Username: username,
		Params:   fromUserParams(p),
	}
	if err := c.do(ctx, http.MethodPost, "/v1/users", req, &dto); err != nil {
		return nil, err
	}
	u := dto.toAPI()
	return &u, nil
}

func (c *Client) UpdateUser(ctx context.Context, username string, p adminapi.UserParams) error {
	return c.do(ctx, http.MethodPatch, "/v1/users/"+url.PathEscape(username), fromUserParams(p), nil)
}

func (c *Client) DeleteUser(ctx context.Context, username string) error {
	return c.do(ctx, http.MethodDelete, "/v1/users/"+url.PathEscape(username), nil, nil)
}

func (c *Client) ListNetworks(ctx context.Context, username string) ([]adminapi.NetworkStatus, error) {
	var dtos []NetworkStatus
	path := "/v1/users/" + url.PathEscape(username) + "/networks"
	if err := c.do(ctx, http.MethodGet, path, nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.NetworkStatus, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) GetNetwork(ctx context.Context, username string, id int64) (*adminapi.NetworkStatus, error) {
	var dto NetworkStatus
	path := fmt.Sprintf("/v1/users/%s/networks/%d", url.PathEscape(username), id)
	if err := c.do(ctx, http.MethodGet, path, nil, &dto); err != nil {
		return nil, err
	}
	ns := dto.toAPI()
	return &ns, nil
}

func (c *Client) CreateNetwork(ctx context.Context, username string, p adminapi.NetworkParams) (*adminapi.Network, error) {
	var dto Network
	path := "/v1/users/" + url.PathEscape(username) + "/networks"
	if err := c.do(ctx, http.MethodPost, path, fromNetworkParams(p), &dto); err != nil {
		return nil, err
	}
	n := dto.toAPI()
	return &n, nil
}

func (c *Client) UpdateNetwork(ctx context.Context, username string, id int64, p adminapi.NetworkParams) error {
	path := fmt.Sprintf("/v1/users/%s/networks/%d", url.PathEscape(username), id)
	return c.do(ctx, http.MethodPatch, path, fromNetworkParams(p), nil)
}

func (c *Client) DeleteNetwork(ctx context.Context, username string, id int64) error {
	path := fmt.Sprintf("/v1/users/%s/networks/%d", url.PathEscape(username), id)
	return c.do(ctx, http.MethodDelete, path, nil, nil)
}

func (c *Client) RecentLogs(ctx context.Context, limit int, minLevel slog.Level) ([]adminapi.LogRecord, error) {
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	q.Set("level", minLevel.String())

	var dtos []LogRecord
	if err := c.do(ctx, http.MethodGet, "/v1/logs?"+q.Encode(), nil, &dtos); err != nil {
		return nil, err
	}
	out := make([]adminapi.LogRecord, len(dtos))
	for i, d := range dtos {
		out[i] = d.toAPI()
	}
	return out, nil
}

func (c *Client) do(ctx context.Context, method, path string, reqBody, respBody any) error {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode >= 400 {
		var er ErrorResponse
		if err := json.Unmarshal(data, &er); err == nil && (er.Code != "" || er.Error != "") {
			return &APIError{
				StatusCode: resp.StatusCode,
				Code:       er.Code,
				Message:    er.Error,
			}
		}
		return &APIError{
			StatusCode: resp.StatusCode,
			Message:    http.StatusText(resp.StatusCode),
		}
	}

	if respBody == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	if err := json.Unmarshal(data, respBody); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}
