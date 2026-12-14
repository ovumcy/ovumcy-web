package i18n

import (
	"reflect"
	"strings"
	"testing"
)

// TestMessagesServesTheMergedCatalogueWithoutCopying (WEB-289): every request
// reads its catalogue through Messages, a refused one included, so the call
// must hand back the one merged map rather than rebuild it, while still laying
// the language over the default for a key it lacks.
func TestMessagesServesTheMergedCatalogueWithoutCopying(t *testing.T) {
	manager, err := NewManager(LangEN)
	if err != nil {
		t.Fatalf("init i18n manager: %v", err)
	}

	if reflect.ValueOf(manager.Messages(LangDE)).Pointer() != reflect.ValueOf(manager.Messages("de-DE")).Pointer() {
		t.Fatal("Messages returned a different map per call: it rebuilds the catalogue per request")
	}

	german := manager.Messages("de-DE")
	for key, value := range manager.locales[LangDE] {
		if german[key] != value {
			t.Fatalf("Messages(de-DE)[%q] = %q, want the German %q", key, german[key], value)
		}
	}
	for key, value := range manager.locales[LangEN] {
		if _, ok := manager.locales[LangDE][key]; !ok && german[key] != value {
			t.Fatalf("Messages(de-DE)[%q] = %q, want the default's %q for a key German lacks", key, german[key], value)
		}
	}
	if fallback := manager.Messages("xx"); len(fallback) != len(manager.locales[LangEN]) {
		t.Fatalf("Messages(xx) has %d keys, want the default catalogue's %d", len(fallback), len(manager.locales[LangEN]))
	}
	if reflect.ValueOf(manager.Messages("xx")).Pointer() != reflect.ValueOf(manager.Messages(LangEN)).Pointer() {
		t.Fatal("Messages(xx) is not the default language's own map")
	}
}

// TestNewManagerRefusesAnUnsupportedDefault (WEB-609): an unsupported default
// used to install an empty catalogue, so a request naming no language got an
// empty medical disclaimer. The manager refuses it, naming the shipped codes.
func TestNewManagerRefusesAnUnsupportedDefault(t *testing.T) {
	_, err := NewManager("xx")
	if err == nil {
		t.Fatal("NewManager(xx) accepted an unsupported default")
	}
	for _, want := range []string{`"xx"`, "DEFAULT_LANGUAGE", LangEN, LangMS} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not name %s", err, want)
		}
	}
}

// TestNewManagerDefaultsEveryLookupToACompleteCatalogue: a blank default is
// English, a regional tag resolves to its base locale, and every unsupported
// lookup answers with that default's full catalogue.
func TestNewManagerDefaultsEveryLookupToACompleteCatalogue(t *testing.T) {
	for raw, want := range map[string]string{"": LangEN, "  ": LangEN, "de-AT": LangDE, "RU": LangRU} {
		manager, err := NewManager(raw)
		if err != nil {
			t.Fatalf("NewManager(%q): %v", raw, err)
		}
		if manager.DefaultLanguage() != want {
			t.Fatalf("NewManager(%q).DefaultLanguage() = %q, want %q", raw, manager.DefaultLanguage(), want)
		}
		if disclaimer := manager.Messages("xx")["medical.disclaimer"]; disclaimer == "" {
			t.Fatalf("NewManager(%q): Messages(xx) carries no medical disclaimer", raw)
		}
	}
}
