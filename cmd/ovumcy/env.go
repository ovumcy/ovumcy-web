package main

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/logsafe"
)

func getEnv(key string, fallback string) string {
	value := os.Getenv(key)
	if value == "" {
		return fallback
	}
	return value
}

func getEnvInt(key string, fallback int) int {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 {
		log.Printf("invalid %s=%q, using fallback %d", key, value, fallback) // #nosec G706 -- key is a compile-time literal and value is os.Getenv(key), read once at boot (main.go's mustLoadRuntimeConfig) from the operator's own deployment env; same operator-managed-startup-configuration boundary as the G304 exception on internal/security/local_file.go, never reachable from a request.
		return fallback
	}
	return parsed
}

// getEnvIntInRange parses an integer env var and accepts it only within the
// inclusive [min, max] range, falling back otherwise. Unlike getEnvInt (which
// rejects anything below 1), it admits 0, which is required for
// REMINDER_SCHEDULER_HOUR where 0 is a valid midnight run hour.
func getEnvIntInRange(key string, fallback, minValue, maxValue int) int {
	parsed, err := getEnvIntInRangeStrict(key, fallback, minValue, maxValue)
	if err != nil {
		log.Printf("%s, using fallback %d", logsafe.BootError(err), fallback) // #nosec G706 -- same operator-managed-startup-configuration boundary as getEnvInt above: value is read once at boot from the operator's own env, never from a request.
		return fallback
	}
	return parsed
}

// getEnvIntInRangeStrict reads an integer env var like getEnvIntInRange but
// refuses a set value that is not an integer within [min, max] instead of
// falling back, for the settings where the fallback is a posture the operator
// did not choose. Unset is still the documented default.
func getEnvIntInRangeStrict(key string, fallback, minValue, maxValue int) (int, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}

	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < minValue || parsed > maxValue {
		return 0, fmt.Errorf("invalid %s=%q: expected a whole number from %d to %d", key, value, minValue, maxValue)
	}
	return parsed, nil
}

// getEnvDurationInRange parses a duration env var and accepts it only within the
// inclusive [min, max] range, falling back otherwise — the duration twin of
// getEnvIntInRange. Every duration setting has an upper bound that is part of
// its contract, so there is no unbounded variant.
func getEnvDurationInRange(key string, fallback, minValue, maxValue time.Duration) time.Duration {
	value, _ := lookupEnvDurationInRange(key, fallback, minValue, maxValue)
	return value
}

// lookupEnvDurationInRange is getEnvDurationInRange that also says whether the
// value was usable: false means the variable was set and refused (logged), so
// a caller that pairs it with another setting can fall back on both.
func lookupEnvDurationInRange(key string, fallback, minValue, maxValue time.Duration) (time.Duration, bool) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, true
	}

	parsed, err := time.ParseDuration(value)
	if err != nil || parsed < minValue || parsed > maxValue {
		log.Printf("invalid %s=%q, using fallback %s", key, value, fallback) // #nosec G706 -- same operator-managed-startup-configuration boundary as getEnvInt above: value is read once at boot from the operator's own env, never from a request.
		return fallback, false
	}
	return parsed, true
}

// getEnvTimeoutStrict reads a timeout where 0 means none. A set value that is
// neither 0 nor a duration within [min, max] is refused, for the reason
// getEnvIntInRangeStrict gives.
func getEnvTimeoutStrict(key string, fallback, minValue, maxValue time.Duration) (time.Duration, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}

	parsed, err := time.ParseDuration(value)
	if err != nil || (parsed != 0 && (parsed < minValue || parsed > maxValue)) {
		return 0, fmt.Errorf("invalid %s=%q: expected 0 (no limit) or a duration from %s to %s, for example 45m or 12h", key, value, minValue, maxValue)
	}
	return parsed, nil
}

// parseBoolEnvValue holds the accepted vocabulary for every boolean env var. Both
// getEnvBool and getEnvBoolStrict route through it so the lenient and the
// refusing getter can never accept different spellings of the same value.
func parseBoolEnvValue(value string) (bool, bool) {
	switch strings.ToLower(value) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func getEnvBool(key string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}

	parsed, ok := parseBoolEnvValue(value)
	if !ok {
		log.Printf("invalid %s=%q, using fallback %t", key, value, fallback) // #nosec G706 -- same operator-managed-startup-configuration boundary as getEnvInt above: value is read once at boot from the operator's own env, never from a request.
		return fallback
	}
	return parsed
}

// getEnvBoolStrict reads a boolean env var like getEnvBool but refuses an
// unparseable value instead of falling back to the default.
//
// It is used for the security-relevant toggles, where a typo silently lands
// the instance on a posture the operator did not choose — COOKIE_SECURE,
// HSTS_ENABLED, TRUST_PROXY_ENABLED, WEBHOOK_BLOCK_PRIVATE_ADDRESSES,
// AUDIT_LOG_ENABLED, OIDC_ENABLED. There a typo (COOKIE_SECURE=ture) used to
// start the process on the default, so what the instance ran with could not be
// answered from the operator's env file, only from the boot log. An unset
// value is still the documented default; only a value the operator wrote and
// this process cannot read stops the boot, naming the key and the value.
func getEnvBoolStrict(key string, fallback bool) (bool, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback, nil
	}

	parsed, ok := parseBoolEnvValue(value)
	if !ok {
		return false, fmt.Errorf("invalid %s=%q: expected one of 1/true/yes/on or 0/false/no/off", key, value)
	}
	return parsed, nil
}

func parseCSV(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			result = append(result, trimmed)
		}
	}
	return result
}
