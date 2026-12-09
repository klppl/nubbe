package adminapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
)

const AccountConfigVersion = 1

// AccountConfig is a portable configuration document with no database IDs.
type AccountConfig struct {
	Version         int                    `json:"version"`
	SecretsIncluded bool                   `json:"secrets_included,omitempty"`
	Away            *AccountConfigAway     `json:"away,omitempty"`
	Networks        []AccountConfigNetwork `json:"networks"`
	Settings        []AccountConfigSetting `json:"settings,omitempty"`
}

type AccountConfigAway struct {
	Message      string `json:"message"`
	DelaySeconds int    `json:"delay_seconds"`
	Nick         string `json:"nick"`
}

type AccountConfigNetwork struct {
	Name                  string                    `json:"name,omitempty"`
	Address               string                    `json:"address"`
	Nick                  string                    `json:"nick,omitempty"`
	Username              string                    `json:"username,omitempty"`
	Realname              string                    `json:"realname,omitempty"`
	CertFingerprint       string                    `json:"cert_fingerprint,omitempty"`
	TLSInsecureSkipVerify bool                      `json:"tls_insecure_skip_verify,omitempty"`
	Proxy                 string                    `json:"proxy,omitempty"`
	Enabled               bool                      `json:"enabled"`
	AutoAway              bool                      `json:"auto_away"`
	Away                  AccountConfigAway         `json:"away"`
	Buffextras            *bool                     `json:"buffextras,omitempty"`
	Channels              []AccountConfigChannel    `json:"channels,omitempty"`
	Settings              []AccountConfigSetting    `json:"settings,omitempty"`
	Credentials           *AccountConfigCredentials `json:"credentials,omitempty"`
}

type AccountConfigCredentials struct {
	Pass    string             `json:"pass,omitempty"`
	Perform []string           `json:"perform,omitempty"`
	SASL    *AccountConfigSASL `json:"sasl,omitempty"`
}

type AccountConfigSASL struct {
	Mechanism   string `json:"mechanism"`
	Username    string `json:"username,omitempty"`
	Password    string `json:"password,omitempty"`
	Certificate []byte `json:"certificate,omitempty"`
	PrivateKey  []byte `json:"private_key,omitempty"`
}

type AccountConfigChannel struct {
	Name               string `json:"name"`
	Key                string `json:"key,omitempty"`
	Detached           bool   `json:"detached,omitempty"`
	RelayDetached      string `json:"relay_detached,omitempty"`
	ReattachOn         string `json:"reattach_on,omitempty"`
	DetachAfterSeconds int64  `json:"detach_after_seconds,omitempty"`
	DetachOn           string `json:"detach_on,omitempty"`
}

type AccountConfigSetting struct {
	Plugin string `json:"plugin"`
	Key    string `json:"key"`
	Value  string `json:"value"`
}

type AccountConfigImportOptions struct {
	DryRun         bool `json:"dry_run,omitempty"`
	IncludeSecrets bool `json:"include_secrets,omitempty"`
}

type AccountConfigSummary struct {
	Networks int  `json:"networks"`
	Channels int  `json:"channels"`
	Settings int  `json:"settings"`
	Away     bool `json:"away"`
	Applied  bool `json:"applied"`
}

type AccountConfigService interface {
	ExportAccountConfig(ctx context.Context, username string, includeSecrets bool) (AccountConfig, error)
	ImportAccountConfig(ctx context.Context, username string, doc AccountConfig, options AccountConfigImportOptions) (AccountConfigSummary, error)
}

func ReadAccountConfig(r io.Reader) (AccountConfig, error) {
	var doc AccountConfig
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return AccountConfig{}, InvalidError("invalid account configuration JSON")
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return AccountConfig{}, InvalidError("expected one account configuration document")
	}
	return doc, nil
}
