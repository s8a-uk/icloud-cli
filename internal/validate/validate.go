package validate

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

var (
	reCode6     = regexp.MustCompile(`^[0-9]{6}$`)
	reFieldName = regexp.MustCompile(`^[a-zA-Z0-9_]+(\.[a-zA-Z0-9_]+)*$`)
	reDaysDur   = regexp.MustCompile(`^([0-9]+)d$`)
)

// AppleID checks that account is non-empty and looks like an Apple ID.
func AppleID(account string) error {
	a := strings.TrimSpace(account)
	if a == "" {
		return apperr.Usage("missing_account", "Apple ID is required (--account or ICLOUD_ACCOUNT)")
	}
	if strings.ContainsAny(a, " \t\r\n/\\") {
		return apperr.Usage("invalid_account", "Apple ID contains invalid whitespace or path characters")
	}
	return nil
}

// TwoFACode validates a 6-digit numeric 2FA code.
func TwoFACode(code string) error {
	if !reCode6.MatchString(code) {
		return apperr.Usage("invalid_2fa_code", "2FA code must be exactly 6 digits")
	}
	return nil
}

// Fields validates a comma-separated --fields specification and returns the field list.
func Fields(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		f := strings.TrimSpace(p)
		if !reFieldName.MatchString(f) {
			return nil, apperr.Usage("invalid_fields", fmt.Sprintf("invalid field name %q", f))
		}
		out = append(out, f)
	}
	return out, nil
}

// Duration parses Go durations (e.g. "336h", "30s") as well as day shorthand ("14d").
func Duration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(raw)
	if m := reDaysDur.FindStringSubmatch(s); m != nil {
		days, err := strconv.Atoi(m[1])
		if err != nil || days < 0 {
			return 0, apperr.Usage("invalid_duration", fmt.Sprintf("invalid duration %q", raw))
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, apperr.Usage("invalid_duration", fmt.Sprintf("invalid duration %q", raw))
	}
	return d, nil
}
