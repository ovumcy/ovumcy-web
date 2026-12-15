package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestStaticAssetIsNotServedUnderATrailingSlash(t *testing.T) {
	app := fiber.New()
	app.Use("/static", newStaticAssetHandler(""))

	for path, want := range map[string]int{
		"/static/js/app.js":  http.StatusOK,
		"/static/js/app.js/": http.StatusNotFound,
	} {
		response, err := app.Test(httptest.NewRequest(http.MethodGet, path, nil), testConfigNoTimeout)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = response.Body.Close()
		if response.StatusCode != want {
			t.Fatalf("%s: status %d, want %d", path, response.StatusCode, want)
		}
	}
}

func TestStaticSVGDeclaresItsCharset(t *testing.T) {
	app := fiber.New()
	app.Use("/static", newStaticAssetHandler(""))

	response, err := app.Test(httptest.NewRequest(http.MethodGet, "/static/favicon.svg", nil), testConfigNoTimeout)
	if err != nil {
		t.Fatalf("svg request failed: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	if got := response.Header.Get("Content-Type"); got != "image/svg+xml; charset=utf-8" {
		t.Fatalf("svg Content-Type = %q", got)
	}
}
