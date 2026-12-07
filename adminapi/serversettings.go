package adminapi

import (
	"context"
	"strconv"
	"strings"
)

type ServerSetting struct {
	Key    string `json:"key"`
	Value  string `json:"value"`
	Source string `json:"source"`
}

type ServerSettingsService interface {
	GetServerSettings(context.Context) ([]ServerSetting, error)
	UpdateServerSetting(context.Context, string, string) error
	ResetServerSetting(context.Context, string) error
}

func ServerSettingKeys() []string {
	return []string{"title", "motd", "max-user-networks"}
}

func NormalizeServerSetting(key, value string) (string, error) {
	switch key {
	case "title":
		if strings.ContainsAny(value, "\r\n\x00") {
			return "", InvalidError("title must be a single line")
		}
	case "motd":
		value = strings.ReplaceAll(value, "\r\n", "\n")
		if strings.ContainsAny(value, "\r\x00") {
			return "", InvalidError("MOTD contains an invalid character")
		}
	case "max-user-networks":
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < -1 {
			return "", InvalidError("max user networks must be -1 (unlimited) or a nonnegative integer")
		}
		value = strconv.Itoa(n)
	default:
		return "", ErrNotFound
	}
	return value, nil
}
