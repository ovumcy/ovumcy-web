package main

import (
	"strings"
	"testing"
	"time"
)

func TestLoadRuntimeConfigPublicBaseURL(t *testing.T) {
	t.Run("unset keeps the request-derived URL", func(t *testing.T) {
		minimalRuntimeEnv(t)
		config, err := loadRuntimeConfig(time.UTC)
		if err != nil {
			t.Fatalf("load runtime config: %v", err)
		}
		if config.PublicBaseURL != "" {
			t.Fatalf("PublicBaseURL = %q, want empty", config.PublicBaseURL)
		}
	})
	t.Run("a set origin is normalised", func(t *testing.T) {
		minimalRuntimeEnv(t)
		t.Setenv("PUBLIC_BASE_URL", " HTTPS://Ovumcy.Example:8443/ ")
		config, err := loadRuntimeConfig(time.UTC)
		if err != nil {
			t.Fatalf("load runtime config: %v", err)
		}
		if config.PublicBaseURL != "https://ovumcy.example:8443" {
			t.Fatalf("PublicBaseURL = %q", config.PublicBaseURL)
		}
	})
	t.Run("refuses an http origin on a COOKIE_SECURE instance", func(t *testing.T) {
		minimalRuntimeEnv(t)
		t.Setenv("COOKIE_SECURE", "true")
		t.Setenv("PUBLIC_BASE_URL", "http://ovumcy.example")
		if _, err := loadRuntimeConfig(time.UTC); err == nil || !strings.Contains(err.Error(), "PUBLIC_BASE_URL") {
			t.Fatalf("an http origin booted with COOKIE_SECURE=true: %v", err)
		}
	})
	for _, value := range []string{"ovumcy.example", "ftp://ovumcy.example", "https://ovumcy.example/app", "https://user@ovumcy.example", "https://ovumcy.example/?x=1"} {
		t.Run("refuses "+value, func(t *testing.T) {
			minimalRuntimeEnv(t)
			t.Setenv("PUBLIC_BASE_URL", value)
			_, err := loadRuntimeConfig(time.UTC)
			if err == nil {
				t.Fatalf("PUBLIC_BASE_URL=%q booted", value)
			}
			if !strings.Contains(err.Error(), "PUBLIC_BASE_URL") {
				t.Fatalf("the refusal does not name the key: %v", err)
			}
		})
	}
}
