package adminapi

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	MaxAwayDelaySeconds = 86400 // 24 hours
	MaxAwayMessageLen   = 300
	MaxAwayNickLen      = 64
)

// ValidateAwayMessage trims and validates an auto-away reason string.
// Empty string is valid (clears the override / uses default).
func ValidateAwayMessage(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.ContainsAny(s, "\r\n") {
		return "", InvalidError("away message must be a single line")
	}
	if len(s) > MaxAwayMessageLen {
		return "", InvalidError(fmt.Sprintf("away message must be at most %d bytes", MaxAwayMessageLen))
	}
	return s, nil
}

// ValidateAwayNick trims and validates an away nick or template (such as
// "%nick%_away" or "alex_away"). Empty string clears the setting.
func ValidateAwayNick(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, " \t\r\n,") {
		return "", InvalidError("away nick must not contain whitespace or commas")
	}
	if strings.HasPrefix(s, ":") || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "&") {
		return "", InvalidError("away nick has an invalid leading character")
	}
	if len(s) > MaxAwayNickLen {
		return "", InvalidError(fmt.Sprintf("away nick must be at most %d bytes", MaxAwayNickLen))
	}
	return s, nil
}

// ValidateUserAwayDelay validates a user-level away delay in seconds.
func ValidateUserAwayDelay(sec int) error {
	if sec < 0 || sec > MaxAwayDelaySeconds {
		return InvalidError(fmt.Sprintf("away delay must be between 0 and %d seconds", MaxAwayDelaySeconds))
	}
	return nil
}

// ValidateNetworkAwayDelay validates a network-level away delay in seconds
// (-1 inherits the user default).
func ValidateNetworkAwayDelay(sec int) error {
	if sec < -1 || sec > MaxAwayDelaySeconds {
		return InvalidError(fmt.Sprintf("away delay must be -1 (inherit) or between 0 and %d seconds", MaxAwayDelaySeconds))
	}
	return nil
}

// ParseAwayDelay parses an away delay from CLI/chat input. It accepts
// "inherit" or "-1" (when allowInherit is true), integer seconds (e.g. "120"),
// or Go duration strings (e.g. "2m", "30s", "1m30s").
func ParseAwayDelay(raw string, allowInherit bool) (int, error) {
	s := strings.TrimSpace(raw)
	if allowInherit && (s == "" || strings.EqualFold(s, "inherit") || strings.EqualFold(s, "default") || s == "-1") {
		return -1, nil
	}
	if s == "" {
		return 0, nil
	}
	if v, err := strconv.Atoi(s); err == nil {
		if allowInherit {
			if err := ValidateNetworkAwayDelay(v); err != nil {
				return 0, err
			}
		} else {
			if err := ValidateUserAwayDelay(v); err != nil {
				return 0, err
			}
		}
		return v, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, InvalidError(fmt.Sprintf("invalid away delay %q (use seconds like 120 or duration like 2m)", raw))
	}
	if d < 0 || d%time.Second != 0 {
		return 0, InvalidError(fmt.Sprintf("away delay %q must be a non-negative whole number of seconds", raw))
	}
	sec := int(d / time.Second)
	if allowInherit {
		if err := ValidateNetworkAwayDelay(sec); err != nil {
			return 0, err
		}
	} else {
		if err := ValidateUserAwayDelay(sec); err != nil {
			return 0, err
		}
	}
	return sec, nil
}
