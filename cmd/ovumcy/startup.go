package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/ovumcy/ovumcy-web/internal/api"
	"github.com/ovumcy/ovumcy-web/internal/models"
	"github.com/ovumcy/ovumcy-web/internal/security"
	"github.com/ovumcy/ovumcy-web/internal/services"
)

// sessionIdleTimeoutWarnings names each idle limit the operator turned off or
// made longer than the default. A shorter one is stricter and says nothing.
func sessionIdleTimeoutWarnings(config runtimeConfig) []string {
	var warnings []string
	for _, setting := range []struct {
		key, sessions string
		value, normal time.Duration
	}{
		{"SESSION_IDLE_TIMEOUT", "a sign-in without \"Remember me\"", config.SessionIdleTimeout, services.DefaultSessionIdleTimeout},
		{"REMEMBER_ME_IDLE_TIMEOUT", "a sign-in with \"Remember me\" ticked", config.RememberMeIdleTimeout, services.DefaultRememberedSessionIdleTimeout},
	} {
		switch {
		case setting.value == 0:
			warnings = append(warnings, fmt.Sprintf("WARNING: %s=0 — %s is never ended for inactivity, only when its full lifetime runs out. A device left open, or a session cookie taken from one, stays usable until then. Unset it for the default of %s.", setting.key, setting.sessions, setting.normal))
		case setting.value > setting.normal:
			warnings = append(warnings, fmt.Sprintf("WARNING: %s=%s — %s ends after %s without use instead of %s. A device left open, or a session cookie taken from one, stays usable that long.", setting.key, setting.value, setting.sessions, setting.value, setting.normal))
		}
	}
	return warnings
}

func webhookURLPolicyWarnings(policy services.WebhookURLPolicy) []string {
	var warnings []string
	if policy.AllowHTTP {
		warnings = append(warnings, "WARNING: WEBHOOK_ALLOW_HTTP=true — webhook reminders may be sent over plain http, where anyone on the network path can read them and any token in the address. Unset it to send over https only.")
	}
	switch {
	case policy.AnyPort:
		warnings = append(warnings, "WARNING: WEBHOOK_ALLOWED_PORTS=any — a webhook address may use any port, so an account holder can aim a reminder at any service this server reaches. Unset it for the default of 443 and 8443.")
	case policy.WidensPorts():
		warnings = append(warnings, fmt.Sprintf("WARNING: WEBHOOK_ALLOWED_PORTS=%v — a webhook address may use a port other than 443 and 8443. Unset it for the default.", policy.Ports))
	}
	return warnings
}

// logWebhookURLPolicyWarnings also runs in the operator commands: each reads
// its own environment, which may be wider than the server's.
func logWebhookURLPolicyWarnings(policy services.WebhookURLPolicy) {
	for _, warning := range webhookURLPolicyWarnings(policy) {
		log.Printf("%s", warning)
	}
}

// webhookNotifyLister reads every account's stored webhook row.
type webhookNotifyLister interface {
	ListAllForNotify(ctx context.Context) ([]models.WebhookNotifyRecord, error)
}

// logPolicyRefusedWebhooks says at boot how many stored, enabled addresses the
// URL policy refuses. It names no host, account or address, and a read failure
// does not stop the boot.
func logPolicyRefusedWebhooks(ctx context.Context, users webhookNotifyLister, settings *services.WebhookSettingsService) {
	records, err := users.ListAllForNotify(ctx)
	if err != nil {
		log.Printf("webhook address check skipped: the stored settings could not be read")
		return
	}
	if count := settings.CountPolicyRefusedDestinations(records); count > 0 {
		log.Printf("WARNING: %d stored and enabled webhook address(es) are refused by the scheme or port policy, so no reminder is sent to them. To keep sending to them, set WEBHOOK_ALLOW_HTTP=true or list the ports in WEBHOOK_ALLOWED_PORTS; otherwise their owners must enter a new address.", count)
	}
}

// twoFactorNotices names a widened code window and a required second factor.
func twoFactorNotices(config runtimeConfig) []string {
	var notices []string
	if config.TOTPAcceptNextCode {
		notices = append(notices, "WARNING: TOTP_ACCEPT_NEXT_CODE=true — two-factor sign-in also accepts the code of the next 30-second step, so a code is usable before its time. Set the clock of the server and of the authenticator instead, then unset it.")
	}
	if config.RequireTOTP {
		notices = append(notices, "NOTE: REQUIRE_TOTP=true — an account without two-factor sign-in reaches only its setup page and sign-out until it is set up. Until then anyone who knows its password can set it up. Calendar feed links and webhooks are not stopped.")
	}
	return notices
}

func logStartup(config runtimeConfig) {
	_, address := listenTarget(config.ListenAddress, config.Port)
	log.Printf(
		"Ovumcy listening on http://%s (rev: %s, tz: %s, registration=%s, oidc=%t, audit_log=%t, hsts=%t, rate_limits: login=%d/%s api=%d/%s, trusted_proxy=%t)",
		address,
		buildRevision(),
		config.Location.String(),
		config.RegistrationMode,
		config.OIDC.Enabled,
		config.AuditLogEnabled,
		config.HSTSEnabled,
		config.RateLimits.LoginMax,
		config.RateLimits.LoginWindow,
		config.RateLimits.APIMax,
		config.RateLimits.APIWindow,
		config.Proxy.Enabled,
	)
	if config.HSTSEnabled {
		log.Printf("NOTE: HSTS_ENABLED=true — sending Strict-Transport-Security with a 1-year max-age (max-age=31536000; includeSubDomains). Browsers will refuse plain HTTP for this host for a year; only enable when committed to HTTPS. Set HSTS_ENABLED=false to keep secure cookies without the HTTPS pin.")
	}
	if config.OIDC.Enabled && config.OIDC.ResponseMode == security.OIDCResponseModeQuery {
		log.Printf("NOTE: OIDC_RESPONSE_MODE=query — the identity provider returns the authorization code in the callback URL (a GET redirect), so it can appear in reverse-proxy and browser-history logs. This is safe: the code is unusable without the PKCE verifier, which never leaves the sealed HttpOnly state cookie. Still, restrict access to any log that records full request URLs. Set OIDC_RESPONSE_MODE=form_post (the default) if your provider supports it.")
	}
	if config.ReminderScheduler.Enabled {
		log.Printf("NOTE: REMINDER_SCHEDULER_ENABLED=true — the built-in daily reminder scheduler is ON and will make outbound webhook calls once per day at local hour %02d:00 (%s) from this process. This is an always-on component; disable it instantly with REMINDER_SCHEDULER_ENABLED=false (delivery also still requires each owner's webhook to be configured and enabled).", config.ReminderScheduler.Hour, config.Location.String())
	}
	if config.RememberMeTTLDays != api.RememberMeTTLDaysDefault {
		log.Printf("NOTE: REMEMBER_ME_TTL_DAYS=%d — a sign-in with \"Remember me\" ticked lasts %d days instead of %d. A session cookie taken from a device stays usable that long; a password change, a 2FA change or regenerating recovery codes still signs out every other device at once.", config.RememberMeTTLDays, config.RememberMeTTLDays, api.RememberMeTTLDaysDefault)
	}
	for _, warning := range sessionIdleTimeoutWarnings(config) {
		log.Printf("%s", warning)
	}
	if config.RequestHeadersMaxBytes > requestHeadersMaxBytesDefault {
		log.Printf("NOTE: REQUEST_HEADERS_MAX_BYTES=%d — request headers may take up to %d bytes instead of %d. Every open connection, signed in or not, holds at least that much memory and up to three times as much.", config.RequestHeadersMaxBytes, config.RequestHeadersMaxBytes, requestHeadersMaxBytesDefault)
	}
	for _, notice := range twoFactorNotices(config) {
		log.Printf("%s", notice)
	}
	if config.MaxOpenConnections > maxOpenConnectionsDefault {
		log.Printf("NOTE: MAX_OPEN_CONNECTIONS=%d — the server holds up to %d connections at once instead of %d. A client that has not signed in can make each one hold about 300 KB, so give the server memory to match.", config.MaxOpenConnections, config.MaxOpenConnections, maxOpenConnectionsDefault)
	}
	if config.Proxy.Enabled {
		log.Printf("trusted proxy config: header=%s trusted_proxy_count=%d", config.Proxy.Header, len(config.Proxy.TrustedProxies))
	}
	if warning := proxyHeaderRateLimitWarning(config.Proxy); warning != "" {
		log.Printf("%s", warning)
	}
	for _, warning := range proxyConfigWarnings(config.Proxy) {
		log.Printf("%s", warning)
	}
	if !config.CookieSecure {
		log.Printf("WARNING: COOKIE_SECURE=false — auth cookies are sent without the Secure flag and can be intercepted over plain HTTP. Set COOKIE_SECURE=true when serving over HTTPS (directly or behind a TLS-terminating proxy).")
	} else if config.CookieSecureUnset {
		log.Printf("NOTE: COOKIE_SECURE is unset, so it is on (up to v3.0.1 it was off) — browsers keep the sign-in cookies only on an https:// address. If this server is opened over plain http://, sign-in and sign-up do not work: set COOKIE_SECURE=false. On an HTTPS server set COOKIE_SECURE=true, which also sends Strict-Transport-Security.")
	}
	if !config.Proxy.Enabled {
		log.Printf("WARNING: TRUST_PROXY_ENABLED=false — edge rate limiters key on the direct socket peer; behind a reverse proxy every client shares one bucket. Set TRUST_PROXY_ENABLED=true, TRUSTED_PROXIES, and a proxy-overwritten PROXY_HEADER (for example X-Real-IP) when deployed behind a proxy.")
	}
	if config.RegistrationMode == services.RegistrationModeFirstOwner {
		log.Printf("NOTE: REGISTRATION_MODE is unset (first-owner) — the web sign-up page creates this instance's first account and closes once any account exists. That first sign-up asks for a setup code: run `ovumcy setup-code` on this server to see it. Add further owners with `ovumcy users create`. Up to v2.5.0 an unset value meant open: set REGISTRATION_MODE=open to keep accepting sign-ups from anyone who reaches the page, or REGISTRATION_MODE=closed to refuse even the first.")
	}
	logWebhookURLPolicyWarnings(config.WebhookURLPolicy)
	if config.RegistrationMode == services.RegistrationModeOpen && !config.WebhookBlockPrivate {
		log.Printf("WARNING: REGISTRATION_MODE=open with WEBHOOK_BLOCK_PRIVATE_ADDRESSES=false — anyone who signs up (registration is open) can point their reminder webhook at a private/loopback/link-local address, letting this host's notify pass make blind requests to services on your internal network (SSRF). Open registration blocks private egress by default; unset WEBHOOK_BLOCK_PRIVATE_ADDRESSES (or set it to true) to restore the guard, or set REGISTRATION_MODE=closed to stop untrusted sign-ups.")
	}
	if config.SecretKeyAllowWeak {
		log.Printf("WARNING: SECRET_KEY_ALLOW_WEAK=true — a new server on this configuration starts even under a SECRET_KEY that can be guessed. Unset it once the key comes from `openssl rand -hex 32`.")
	}
	logSecretKeyFileModeWarning()
}
