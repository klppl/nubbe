package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/klppl/nubbe/database"
)

var authHTTPClient = &http.Client{
	Timeout: 10 * time.Second,
}

type httpAuth struct {
	url    string
	client *http.Client
}

var (
	_ PlainAuthenticator = (*httpAuth)(nil)
)

func newHTTP(url string) (*Authenticator, error) {
	return &Authenticator{
		Plain: &httpAuth{
			url:    url,
			client: authHTTPClient,
		},
	}, nil
}

func (auth *httpAuth) AuthPlain(ctx context.Context, db database.Database, username, password string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, auth.url, nil)
	if err != nil {
		return fmt.Errorf("failed to create HTTP auth request: %v", err)
	}
	req.SetBasicAuth(username, password)
	setHTTPForwardedHeader(ctx, req)

	client := auth.client
	if client == nil {
		client = authHTTPClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to send HTTP auth request: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		return newInvalidCredentialsError(errors.New("HTTP auth server returned forbidden"))
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP auth error: %v", resp.Status)
	}
	return nil
}
