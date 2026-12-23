package api

import (
	"errors"
	"strings"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/historygate"
	"github.com/ovumcy/ovumcy-web/internal/i18n"
)

func NewHandler(secret string, location *time.Location, i18nManager *i18n.Manager, cookieSecure bool, dependencies Dependencies) (*Handler, error) {
	secret = strings.TrimSpace(secret)
	if location == nil {
		location = time.Local
	}
	if secret == "" {
		return nil, errors.New("secret key is required")
	}
	if i18nManager == nil {
		return nil, errors.New("i18n manager is required")
	}
	if err := dependencies.Validate(); err != nil {
		return nil, err
	}

	funcMap := newTemplateFuncMap()

	templates, err := parsePageTemplates(funcMap, pageTemplates)
	if err != nil {
		return nil, err
	}

	partials, err := parsePartialTemplates(funcMap, partialTemplateFiles)
	if err != nil {
		return nil, err
	}

	components, err := parseComponentTemplates(funcMap)
	if err != nil { // codecov:ignore -- components/*.html is embedded; the sibling parses above fail the same way and every NewHandler test parses it
		return nil, err // codecov:ignore -- see above
	}

	handler := &Handler{
		secretKey:     []byte(secret),
		location:      location,
		cookieSecure:  cookieSecure,
		i18n:          i18nManager,
		templates:     templates,
		partials:      partials,
		components:    components,
		rememberMeTTL: rememberAuthTokenTTL,
		longAnswers:   historygate.New(concurrentLongAnswers),
	}
	return handler.withDependencies(dependencies), nil
}
