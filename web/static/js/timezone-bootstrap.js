(() => {
  const BASE_COOKIE_NAME = "ovumcy_tz";
  const HOST_COOKIE_NAME = "__Host-ovumcy_tz";

  // The server names the cookie's wire name in base.html: `__Host-ovumcy_tz`
  // under COOKIE_SECURE (WEB-582). Anything else falls back to the base name.
  function timezoneCookieName() {
    const meta = document.querySelector('meta[name="ovumcy-timezone-cookie"]');
    const name = meta ? String(meta.getAttribute("content") || "").trim() : "";
    return name === HOST_COOKIE_NAME ? HOST_COOKIE_NAME : BASE_COOKIE_NAME;
  }

  function isSafeClientTimezone(value) {
    if (!value || value.length > 128) {
      return false;
    }
    return /^[A-Za-z0-9_+/-]+$/.test(value);
  }

  function detectClientTimezone() {
    try {
      const formatter = Intl && Intl.DateTimeFormat ? Intl.DateTimeFormat() : null;
      const options = formatter && formatter.resolvedOptions ? formatter.resolvedOptions() : null;
      const timezone = options && options.timeZone ? String(options.timeZone).trim() : "";
      if (!isSafeClientTimezone(timezone)) {
        return "";
      }
      return timezone;
    } catch {
      return "";
    }
  }

  // A browser-session cookie: the zone is persisted on the account, so the
  // cookie is only the request-side fallback and needs no lifetime of its own.
  function writeClientCookie(name, value) {
    if (!name || !value) {
      return;
    }

    let cookie = `${name}=${value}; Path=/; SameSite=Lax`;
    if (window.location && window.location.protocol === "https:") {
      cookie += "; Secure";
    }
    document.cookie = cookie;
  }

  const timezone = detectClientTimezone();
  if (!timezone) {
    return;
  }

  window.__ovumcyTimezone = timezone;
  writeClientCookie(timezoneCookieName(), timezone);
})();
