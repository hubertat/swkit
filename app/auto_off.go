package app

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// MaxAutoOffSeconds caps a device's AutoOffSeconds: the same 24h ceiling as
// a scene's ToggleTimeoutSeconds and a delayed scene step.
const MaxAutoOffSeconds = int(MaxSceneStepDelay / time.Second)

// ValidateAutoOffSeconds checks a device's AutoOffSeconds against the valid
// range 0..MaxAutoOffSeconds (0 = no auto-off). It is the single range rule
// shared by SwKit.Preflight and ValidateEditableConfig. The message carries
// no device prefix; callers add one.
func ValidateAutoOffSeconds(seconds int) error {
	if seconds < 0 || seconds > MaxAutoOffSeconds {
		return fmt.Errorf("AutoOffSeconds %d out of range (0-%d)", seconds, MaxAutoOffSeconds)
	}
	return nil
}

// autoOffDurationPattern matches a Go duration written only with whole h, m
// and s units ("30m", "1h30m", "90s"). Fractions and sub-second units are
// deliberately outside it.
var autoOffDurationPattern = regexp.MustCompile(`^([0-9]+[hms])+$`)

// autoOffIntegerPattern matches a plain non-negative integer (seconds).
var autoOffIntegerPattern = regexp.MustCompile(`^[0-9]+$`)

// ParseAutoOff parses the auto-off period as typed into a config editor and
// returns it in whole seconds. It is the shared input grammar of the TUI and
// web config editors (schema.js has its JavaScript twin; keep the two, and
// their messages, in step):
//
//	""  or "0"        never (0)
//	"90"              a non-negative integer: seconds
//	"30m", "1h30m"    a Go duration made of whole h, m and s units
//
// Everything else is rejected with a message, never clamped or truncated:
// fractions and sub-second units ("1.5m", "500ms"), negatives, anything over
// MaxAutoOffSeconds (24h), and any other text. Surrounding whitespace is
// ignored. Display uses FormatStepDelay.
func ParseAutoOff(text string) (int, error) {
	s := strings.TrimSpace(text)
	if s == "" {
		return 0, nil
	}

	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("auto off %q must not be negative", s)
	}
	if autoOffIntegerPattern.MatchString(s) {
		n, err := strconv.Atoi(s)
		if err != nil {
			if errors.Is(err, strconv.ErrRange) {
				return 0, autoOffTooLong(s)
			}
			return 0, autoOffInvalid(s)
		}
		if n > MaxAutoOffSeconds {
			return 0, autoOffTooLong(s)
		}
		return n, nil
	}

	if strings.Contains(s, ".") {
		return 0, fmt.Errorf("auto off %q: fractions are not allowed, use whole units such as 1m30s", s)
	}
	if !autoOffDurationPattern.MatchString(s) {
		if _, err := time.ParseDuration(s); err == nil {
			// A valid Go duration that uses ms, us/µs or ns.
			return 0, fmt.Errorf("auto off %q: the smallest unit is a second (s)", s)
		}
		return 0, autoOffInvalid(s)
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		// Only overflow gets here: the pattern admits nothing else invalid.
		return 0, autoOffTooLong(s)
	}
	if d > time.Duration(MaxAutoOffSeconds)*time.Second {
		return 0, autoOffTooLong(s)
	}
	return int(d / time.Second), nil
}

func autoOffInvalid(s string) error {
	return fmt.Errorf("auto off %q is not valid: use whole seconds (90) or a duration such as 30m or 1h30m", s)
}

func autoOffTooLong(s string) error {
	return fmt.Errorf("auto off %q exceeds the maximum of %s", s, FormatStepDelay(time.Duration(MaxAutoOffSeconds)*time.Second))
}
