package i18n

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"sort"
	"strconv"
	"strings"
)

// localesDir is the directory prefix under which locale JSON files are
// embedded (see embed.go).
const localesDir = "locales"

const (
	LangDE = "de"
	LangRU = "ru"
	LangEN = "en"
	LangES = "es"
	LangFR = "fr"
	LangIT = "it"
	LangDA = "da"
	LangMS = "ms"
)

// requiredLocales lists every supported language constant; NewManager fails
// fast at boot if any of them is missing from the embedded locale files.
var requiredLocales = []string{LangDE, LangEN, LangES, LangRU, LangFR, LangIT, LangDA, LangMS}

type Manager struct {
	defaultLanguage string
	locales         map[string]map[string]string
	merged          map[string]map[string]string
	supported       []string
}

func NewManager(defaultLanguage string) (*Manager, error) {
	manager := &Manager{
		locales: map[string]map[string]string{},
	}

	entries, err := localeFiles.ReadDir(localesDir)
	if err != nil {
		return nil, fmt.Errorf("read locales dir: %w", err)
	}

	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".json" {
			continue
		}

		language := strings.TrimSuffix(strings.ToLower(entry.Name()), path.Ext(entry.Name()))
		path := path.Join(localesDir, entry.Name())
		content, err := localeFiles.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read locale %s: %w", language, err)
		}

		messages := map[string]string{}
		if err := json.Unmarshal(content, &messages); err != nil {
			return nil, fmt.Errorf("parse locale %s: %w", language, err)
		}
		if len(messages) == 0 {
			return nil, fmt.Errorf("locale %s is empty", language)
		}

		manager.locales[language] = messages
		manager.supported = append(manager.supported, language)
	}

	if len(manager.supported) == 0 {
		return nil, fmt.Errorf("no locales found in %s", localesDir)
	}

	for _, language := range requiredLocales {
		if _, ok := manager.locales[language]; !ok {
			return nil, fmt.Errorf("required locale %q missing", language)
		}
	}

	sort.Strings(manager.supported)
	// An unsupported default would leave every request that names no language
	// on an empty catalogue: no medical disclaimer, raw keys on the pages.
	manager.defaultLanguage = normalizeLanguageTag(defaultLanguage)
	if manager.defaultLanguage == "" {
		manager.defaultLanguage = LangEN
	}
	if !manager.isSupported(manager.defaultLanguage) {
		return nil, fmt.Errorf("unsupported DEFAULT_LANGUAGE %q: supported codes are %s", defaultLanguage, strings.Join(manager.supported, ", "))
	}
	manager.mergeCatalogues()
	return manager, nil
}

func (manager *Manager) DefaultLanguage() string {
	return manager.defaultLanguage
}

func (manager *Manager) SupportedLanguages() []string {
	result := make([]string, len(manager.supported))
	copy(result, manager.supported)
	return result
}

func (manager *Manager) NormalizeLanguage(raw string) string {
	normalized := normalizeLanguageTag(raw)
	if normalized == "" {
		return manager.defaultLanguage
	}
	if manager.isSupported(normalized) {
		return normalized
	}
	return manager.defaultLanguage
}

// IsSupportedLanguage reports whether raw names a locale this build actually
// ships, after the same tag normalization NormalizeLanguage applies ("ru-RU"
// and "RU" both name "ru").
//
// It is the read-side guard for a language code that arrives from storage
// rather than from a request: NormalizeLanguage cannot serve there, because it
// answers with the default for anything it does not recognize, and a caller
// that must distinguish "not chosen" or "no longer shipped" from "chose the
// default" would read that answer as a deliberate choice.
func (manager *Manager) IsSupportedLanguage(raw string) bool {
	return manager.isSupported(normalizeLanguageTag(raw))
}

func (manager *Manager) DetectFromAcceptLanguage(raw string) string {
	if language, ok := manager.MatchAcceptLanguage(raw); ok {
		return language
	}
	return manager.defaultLanguage
}

// MatchAcceptLanguage is DetectFromAcceptLanguage without the fallback: ok is
// false when no entry of the header names a shipped locale, so a caller can
// tell a negotiated language from the default answered for none. An entry
// weighted q=0 is the client refusing that language (RFC 9110 §12.4.2), so it
// never matches.
func (manager *Manager) MatchAcceptLanguage(raw string) (string, bool) {
	for part := range strings.SplitSeq(raw, ",") {
		segments := strings.Split(strings.TrimSpace(part), ";")
		if refusesLanguage(segments[1:]) {
			continue
		}
		normalized := normalizeLanguageTag(segments[0])
		if manager.isSupported(normalized) {
			return normalized, true
		}
	}
	return "", false
}

func refusesLanguage(params []string) bool {
	for _, param := range params {
		name, value, found := strings.Cut(strings.TrimSpace(param), "=")
		if !found || !strings.EqualFold(strings.TrimSpace(name), "q") {
			continue
		}
		weight, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
		return err == nil && weight <= 0
	}
	return false
}

// Messages returns the language's catalogue overlaid on the default one. The
// map is built once at boot and shared by every caller, so it is read-only: a
// request that is refused (a rate-limited page, say) must not pay for a fresh
// copy of every catalogue entry.
func (manager *Manager) Messages(language string) map[string]string {
	return manager.merged[manager.NormalizeLanguage(language)]
}

func (manager *Manager) mergeCatalogues() {
	manager.merged = make(map[string]map[string]string, len(manager.supported))
	defaultMessages := manager.locales[manager.defaultLanguage]
	for _, language := range manager.supported {
		targetMessages := manager.locales[language]
		result := make(map[string]string, len(defaultMessages)+len(targetMessages))
		maps.Copy(result, defaultMessages)
		maps.Copy(result, targetMessages)
		manager.merged[language] = result
	}
}

func (manager *Manager) isSupported(language string) bool {
	if language == "" {
		return false
	}
	_, ok := manager.locales[language]
	return ok
}

func normalizeLanguageTag(raw string) string {
	language := strings.ToLower(strings.TrimSpace(raw))
	if language == "" {
		return ""
	}
	language = strings.ReplaceAll(language, "_", "-")
	if separator := strings.Index(language, "-"); separator >= 0 {
		language = language[:separator]
	}
	return language
}
