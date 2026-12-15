package api

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// ParsePublicBaseURL validates PUBLIC_BASE_URL: the origin owners reach the
// instance at. Empty is valid and means "not configured". A set value must be
// an absolute http(s) origin — scheme and host, an optional port, nothing else —
// because the app serves its routes from the root; a path, query, fragment or
// userinfo is refused rather than dropped, so a typo cannot silently reveal a
// subscribe URL that does not work. The result carries no trailing slash.
func ParsePublicBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("PUBLIC_BASE_URL %q is not a URL", raw)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("PUBLIC_BASE_URL %q must start with http:// or https://", raw)
	}
	hostname := parsed.Hostname()
	if hostname == "" || strings.HasSuffix(hostname, ".") || strings.Contains(hostname, "%") {
		return "", fmt.Errorf("PUBLIC_BASE_URL %q names no usable host", raw)
	}
	if port := parsed.Port(); port != "" || strings.HasSuffix(parsed.Host, ":") {
		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return "", fmt.Errorf("PUBLIC_BASE_URL %q has an invalid port", raw)
		}
	}
	path := parsed.EscapedPath()
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") || (path != "" && path != "/") {
		return "", fmt.Errorf("PUBLIC_BASE_URL %q must be an origin only (scheme://host[:port]), with no path, query, fragment or credentials", raw)
	}
	return scheme + "://" + strings.ToLower(parsed.Host), nil
}

// SetPublicBaseURL configures the origin the calendar-feed subscribe URL is
// built from. Empty keeps the request-derived fallback.
func (handler *Handler) SetPublicBaseURL(raw string) error {
	base, err := ParsePublicBaseURL(raw)
	if err != nil {
		return err
	}
	handler.publicBaseURL = base
	return nil
}
