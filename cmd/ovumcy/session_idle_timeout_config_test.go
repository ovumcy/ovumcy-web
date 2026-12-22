package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"
)

// ASVS V7.1.1 (WEB-648): both idle limits come from the environment, default to
// 30 minutes and 7 days, and a value that is neither 0 nor in range refuses the
// boot instead of falling back.
func TestASVS_V7_1_1_LoadRuntimeConfigReadsTheIdleTimeouts(t *testing.T) {
	read := func(t *testing.T, key, value string) (runtimeConfig, error) {
		t.Helper()
		minimalRuntimeEnv(t)
		t.Setenv("SESSION_IDLE_TIMEOUT", "")
		t.Setenv("REMEMBER_ME_IDLE_TIMEOUT", "")
		t.Setenv(key, value)
		return loadRuntimeConfig(time.UTC)
	}
	const day = 24 * time.Hour
	for _, tc := range []struct {
		key, value           string
		ordinary, remembered time.Duration
	}{
		{"SESSION_IDLE_TIMEOUT", "", 30 * time.Minute, 7 * day},
		{"SESSION_IDLE_TIMEOUT", "0", 0, 7 * day},
		{"SESSION_IDLE_TIMEOUT", " 5m ", 5 * time.Minute, 7 * day},
		{"SESSION_IDLE_TIMEOUT", "168h", 7 * day, 7 * day},
		{"REMEMBER_ME_IDLE_TIMEOUT", "0", 30 * time.Minute, 0},
		{"REMEMBER_ME_IDLE_TIMEOUT", "8760h", 30 * time.Minute, 365 * day},
	} {
		t.Run("accepts "+tc.key+"="+tc.value, func(t *testing.T) {
			config, err := read(t, tc.key, tc.value)
			if err != nil {
				t.Fatalf("load runtime config: %v", err)
			}
			if config.SessionIdleTimeout != tc.ordinary || config.RememberMeIdleTimeout != tc.remembered {
				t.Fatalf("idle timeouts = %s, %s; want %s, %s", config.SessionIdleTimeout, config.RememberMeIdleTimeout, tc.ordinary, tc.remembered)
			}
		})
	}
	for _, tc := range [][2]string{
		{"SESSION_IDLE_TIMEOUT", "4m"},
		{"SESSION_IDLE_TIMEOUT", "169h"},
		{"SESSION_IDLE_TIMEOUT", "-30m"},
		{"SESSION_IDLE_TIMEOUT", "30"},
		{"SESSION_IDLE_TIMEOUT", "off"},
		{"REMEMBER_ME_IDLE_TIMEOUT", "7d"},
		{"REMEMBER_ME_IDLE_TIMEOUT", "8761h"},
		{"REMEMBER_ME_IDLE_TIMEOUT", "1m"},
	} {
		t.Run("refuses "+tc[0]+"="+tc[1], func(t *testing.T) {
			_, err := read(t, tc[0], tc[1])
			if err == nil {
				t.Fatalf("%s=%q booted", tc[0], tc[1])
			}
			if !strings.Contains(err.Error(), tc[0]) || !strings.Contains(err.Error(), tc[1]) {
				t.Fatalf("the refusal does not name the key and value: %v", err)
			}
		})
	}
}

// Every weakened limit is named at boot; the defaults and a stricter value are
// silent.
func TestASVS_V7_1_1_BootWarnsAboutAWeakenedIdleTimeout(t *testing.T) {
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name                 string
		ordinary, remembered time.Duration
		want                 []string
	}{
		{name: "defaults", ordinary: 30 * time.Minute, remembered: 7 * day},
		{name: "stricter", ordinary: 10 * time.Minute, remembered: day},
		{name: "ordinary off", remembered: 7 * day, want: []string{"WARNING: SESSION_IDLE_TIMEOUT=0 "}},
		{name: "both longer", ordinary: time.Hour, remembered: 30 * day, want: []string{"WARNING: SESSION_IDLE_TIMEOUT=1h0m0s ", "WARNING: REMEMBER_ME_IDLE_TIMEOUT=720h0m0s "}},
		{name: "remembered off", ordinary: 30 * time.Minute, want: []string{"WARNING: REMEMBER_ME_IDLE_TIMEOUT=0 "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := runtimeConfig{Location: time.UTC, Port: "8080", SessionIdleTimeout: tc.ordinary, RememberMeIdleTimeout: tc.remembered}
			warnings := sessionIdleTimeoutWarnings(config)
			if len(warnings) != len(tc.want) {
				t.Fatalf("warnings = %q, want %d", warnings, len(tc.want))
			}
			var logged bytes.Buffer
			previous := log.Writer()
			log.SetOutput(&logged)
			logStartup(config)
			log.SetOutput(previous)
			output := logged.String()
			for i, want := range tc.want {
				if !strings.HasPrefix(warnings[i], want) {
					t.Errorf("warning %d = %q, want prefix %q", i, warnings[i], want)
				}
				if !strings.Contains(output, warnings[i]) {
					t.Errorf("the start does not print %q", warnings[i])
				}
			}
		})
	}
}
