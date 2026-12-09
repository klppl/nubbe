package adminapi

import "context"

// BrowserTwoFactor augments password authentication for browser sessions.
type BrowserTwoFactor interface {
	BrowserTOTPEnabled(ctx context.Context, username string) (bool, error)
	VerifyBrowserTOTP(ctx context.Context, user User, code string) error
	EnableBrowserTOTP(ctx context.Context, user User, secret, code string) ([]string, error)
	ResetBrowserTOTP(ctx context.Context, username string) error
}
