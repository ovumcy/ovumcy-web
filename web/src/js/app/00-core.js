(function () {
  "use strict";

  // Built with createElementNS, never parsed from a string: a Trusted Types
  // CSP refuses an HTML string at innerHTML (WEB-575).
  var PASSWORD_HIDE_ICON = [
    ["path", { d: "M3 3.8 21 20.2" }, true],
    ["path", { d: "M9.9 9.9A3 3 0 0 0 12 15a3 3 0 0 0 2.1-.9" }, true],
    ["path", { d: "M5.5 7.7C4.3 8.7 3.3 10 2.6 12c2.1 3.6 5.6 5.8 9.4 5.8 1.7 0 3.4-.5 4.9-1.4" }, true],
    ["path", { d: "M10.1 6.4c.6-.2 1.2-.2 1.9-.2 3.8 0 7.3 2.2 9.4 5.8-.5.9-1.2 1.8-2 2.6" }, true]
  ];
  var PASSWORD_SHOW_ICON = [
    ["path", { d: "M2.6 12c2.1-3.6 5.6-5.8 9.4-5.8s7.3 2.2 9.4 5.8c-2.1 3.6-5.6 5.8-9.4 5.8S4.7 15.6 2.6 12Z" }, true],
    ["circle", { cx: "12", cy: "12", r: "2.6" }, false]
  ];
  var TOAST_VISIBLE_MS = 5200;
  var TOAST_EXIT_MS = 220;
  var STATUS_CLEAR_MS = 2000;
  var DOWNLOAD_REVOKE_MS = 500;
  var THEME_STORAGE_KEY = "ovumcy_theme";
  var THEME_LIGHT = "light";
  var THEME_DARK = "dark";
  var THEME_SYSTEM = "system";
  var THEME_COLOR_LIGHT = "#fff9f0";
  var THEME_COLOR_DARK = "#18141f";
  var TIMEZONE_COOKIE_NAME = "ovumcy_tz";
  var TIMEZONE_HOST_COOKIE_NAME = "__Host-ovumcy_tz";
  var TIMEZONE_HEADER_NAME = "X-Ovumcy-Timezone";
  var DAY_FORM_ACCOUNT_HEADER_NAME = "X-Ovumcy-Day-Form-Account";
  var PAGE_LANGUAGE_HEADER_NAME = "X-Ovumcy-Page-Lang";
  var ONCE_TIP_STORAGE_PREFIX = "ovumcy_once_tip:";
  var PARSE_HTML_GLOBAL = "ovumcyParseHTMLDocument";

  // Trusted Types (WEB-575): the CSP allows the policies "ovumcy-htmx" and
  // "ovumcy", each created once, here and in refuseHtmxEval, and no default
  // policy. A browser without Trusted Types gets null and takes plain strings.
  function createTrustedTypesPolicy(name, rules) {
    if (!window.trustedTypes || typeof window.trustedTypes.createPolicy !== "function") {
      return null;
    }
    try {
      return window.trustedTypes.createPolicy(name, rules);
    } catch {
      // Refused by the CSP or already taken: every parse below is then refused
      // by the browser, never let through.
      return null;
    }
  }

  // "ovumcy" lets the client read same-origin answers as inert documents
  // (DOMParser runs no script). Its TrustedHTML never leaves this function, so
  // no own code can hand a policy-blessed string to a live HTML sink.
  var OVUMCY_HTML_POLICY = createTrustedTypesPolicy("ovumcy", {
    createHTML: function (html) {
      return html;
    }
  });

  function parseHTMLDocument(text) {
    var html = String(text);
    return new window.DOMParser().parseFromString(OVUMCY_HTML_POLICY ? OVUMCY_HTML_POLICY.createHTML(html) : html, "text/html");
  }

  // settings-import.js is its own bundle and cannot create "ovumcy" a second
  // time; it reads its CSRF refresh through this, read-only.
  if (!Object.prototype.hasOwnProperty.call(window, PARSE_HTML_GLOBAL)) {
    Object.defineProperty(window, PARSE_HTML_GLOBAL, { value: parseHTMLDocument });
  }

  function getEventTarget(event) {
    var target = event && event.target ? event.target : null;
    if (!target) {
      return null;
    }
    if (target.nodeType && target.nodeType !== 1) {
      return target.parentElement || null;
    }
    if (!target.closest && target.parentElement) {
      return target.parentElement;
    }
    return target;
  }

  function closestFromEvent(event, selector) {
    var target = getEventTarget(event);
    if (!target || !target.closest) {
      return null;
    }
    return target.closest(selector);
  }

  function isPrimaryClick(event) {
    return !!event && event.button === 0 && !event.metaKey && !event.ctrlKey && !event.shiftKey && !event.altKey;
  }

  function onDocumentReady(callback) {
    if (document.readyState === "loading") {
      document.addEventListener("DOMContentLoaded", callback);
      return;
    }
    callback();
  }

  // A rendered theme is always light or dark: `data-theme` never carries
  // "system", so every stylesheet rule keeps matching on the two values it
  // already knows.
  function normalizeTheme(value) {
    var theme = String(value || "").trim().toLowerCase();
    if (theme === THEME_DARK || theme === THEME_LIGHT) {
      return theme;
    }
    return "";
  }

  // A stored preference is light, dark, or "system" — the third one is a
  // standing instruction to follow `prefers-color-scheme`, resolved at apply
  // time rather than frozen into storage.
  function normalizeThemePreference(value) {
    if (String(value || "").trim().toLowerCase() === THEME_SYSTEM) {
      return THEME_SYSTEM;
    }
    return normalizeTheme(value);
  }

  function supportsMatchMedia() {
    return typeof window.matchMedia === "function";
  }

  function systemPreferredTheme() {
    if (!supportsMatchMedia()) {
      return THEME_LIGHT;
    }
    return window.matchMedia("(prefers-color-scheme: dark)").matches ? THEME_DARK : THEME_LIGHT;
  }

  function resolveTheme(theme) {
    return normalizeTheme(theme) || systemPreferredTheme();
  }

  function readStoredTheme() {
    try {
      return normalizeThemePreference(window.localStorage.getItem(THEME_STORAGE_KEY));
    } catch {
      return "";
    }
  }

  function writeStoredTheme(theme) {
    var normalized = normalizeThemePreference(theme);
    if (!normalized) {
      return;
    }

    try {
      window.localStorage.setItem(THEME_STORAGE_KEY, normalized);
    } catch {
      // Ignore storage quota and privacy mode errors.
    }
  }

  // The cycle map's two views are a browser-only preference like the theme:
  // each key holds "on" or "off". Nothing stored means the default (both
  // views), so nothing is written to the page until the owner has chosen. At
  // least one view always stays on; if both read "off", the ribbon counts as on.
  var CYCLE_VIEW_KEYS = { ring: "ovumcy_cycle_ring", ribbon: "ovumcy_cycle_ribbon" };

  function readStoredCycleView(view) {
    try {
      var stored = String(window.localStorage.getItem(CYCLE_VIEW_KEYS[view]) || "").trim().toLowerCase();
      return stored === "on" || stored === "off" ? stored : "";
    } catch {
      return "";
    }
  }

  function writeStoredCycleViews(selection) {
    try {
      window.localStorage.setItem(CYCLE_VIEW_KEYS.ring, selection.ring ? "on" : "off");
      window.localStorage.setItem(CYCLE_VIEW_KEYS.ribbon, selection.ribbon ? "on" : "off");
    } catch {
      // Ignore storage quota and privacy mode errors.
    }
  }

  // Both views on every screen: without the ribbon a phone had no picture of
  // the next-period window at all, only the status line's dates.
  function defaultCycleViews() {
    return { ring: true, ribbon: true };
  }

  // The views the page is showing now: what is stored, else the default.
  function currentCycleViews() {
    var fallback = defaultCycleViews();
    var ring = readStoredCycleView("ring");
    var ribbon = readStoredCycleView("ribbon");
    var selection = {
      ring: ring ? ring === "on" : fallback.ring,
      ribbon: ribbon ? ribbon === "on" : fallback.ribbon
    };
    if (!selection.ring && !selection.ribbon) {
      selection.ribbon = true;
    }
    return selection;
  }

  function applyCycleViews(selection) {
    var root = document.documentElement;
    root.setAttribute("data-cycle-ring", selection.ring ? "on" : "off");
    root.setAttribute("data-cycle-ribbon", selection.ribbon ? "on" : "off");
  }

  function updateThemeColorMeta(theme) {
    var meta = document.getElementById("theme-color-meta");
    if (!meta) {
      return;
    }

    meta.setAttribute("content", theme === THEME_DARK ? THEME_COLOR_DARK : THEME_COLOR_LIGHT);
  }

  function applyTheme(theme) {
    var resolved = resolveTheme(theme);
    document.documentElement.setAttribute("data-theme", resolved);
    updateThemeColorMeta(resolved);
    window.__ovumcyTheme = resolved;
    return resolved;
  }

  function currentTheme() {
    var htmlTheme = normalizeTheme(document.documentElement.getAttribute("data-theme"));
    if (htmlTheme) {
      return htmlTheme;
    }

    var known = normalizeTheme(window.__ovumcyTheme);
    if (known) {
      return known;
    }

    return applyTheme(readStoredTheme());
  }

  function currentThemePreference() {
    return readStoredTheme() || currentTheme();
  }

  // "System" has to keep following the system after load: an owner who reads in
  // bed sees the OS flip to dark at sunset, not at the next navigation.
  function bindSystemThemeChanges() {
    if (!supportsMatchMedia()) {
      return;
    }

    var query = window.matchMedia("(prefers-color-scheme: dark)");
    var onSystemThemeChange = function () {
      // An explicit light/dark preference outranks the system; the follow-live
      // branch covers "system" and the never-chosen state, which resolves the
      // same way.
      if (normalizeTheme(readStoredTheme())) {
        return;
      }
      applyTheme(THEME_SYSTEM);
    };

    if (typeof query.addEventListener === "function") {
      query.addEventListener("change", onSystemThemeChange);
      return;
    }
    if (typeof query.addListener === "function") {
      query.addListener(onSystemThemeChange);
    }
  }

  function initThemePreference() {
    applyTheme(readStoredTheme());
    bindSystemThemeChanges();
  }

  function isSafeClientTimezone(value) {
    if (!value || value.length > 128) {
      return false;
    }
    return /^[A-Za-z0-9_+/-]+$/.test(value);
  }

  // The timezone is an owner-scoped rendering preference, so nothing about it
  // is written or sent while nobody is signed in. base.html emits
  // data-persisted-timezone only for a rendered session, and it is the only
  // template that owns <body>, so its presence is the signed-in signal. Without
  // this gate the server's retraction of ovumcy_tz at sign-out would be undone
  // by the very next page load: the bootstrap re-wrote the cookie on every
  // render, and every htmx request carried the header the middleware re-issues
  // it from.
  function signedInPage() {
    return !!(document.body && document.body.hasAttribute("data-persisted-timezone"));
  }

  // A page rendered without a session removes the account-scoped state a
  // signed-in page left in browser storage, so the next person on a shared
  // browser inherits none of it. Runs once the body exists: before that,
  // signedInPage() cannot tell a signed-in page from a signed-out one.
  function clearSignedOutClientState() {
    if (!document.body || signedInPage()) {
      return;
    }
    try {
      window.sessionStorage.removeItem(TIMEZONE_SYNC_STORAGE_KEY);
    } catch {
      // Storage unavailable (privacy mode): there is nothing to remove.
    }
    try {
      for (var index = window.localStorage.length - 1; index >= 0; index--) {
        var key = window.localStorage.key(index);
        if (key && key.indexOf(ONCE_TIP_STORAGE_PREFIX) === 0) {
          window.localStorage.removeItem(key);
        }
      }
    } catch {
      // Storage unavailable (privacy mode): there is nothing to remove.
    }
  }

  function detectClientTimezone() {
    try {
      var formatter = Intl && Intl.DateTimeFormat ? Intl.DateTimeFormat() : null;
      var options = formatter && formatter.resolvedOptions ? formatter.resolvedOptions() : null;
      var timezone = options && options.timeZone ? String(options.timeZone).trim() : "";
      if (!isSafeClientTimezone(timezone)) {
        return "";
      }
      return timezone;
    } catch {
      return "";
    }
  }

  // A browser-session cookie (no Max-Age): the zone is persisted on the
  // account, so the cookie is only the request-side fallback.
  function writeClientCookie(name, value) {
    if (!name || !value) {
      return;
    }
    var cookie = name + "=" + value +
      "; Path=/" +
      "; SameSite=Lax";
    if (window.location && window.location.protocol === "https:") {
      cookie += "; Secure";
    }
    document.cookie = cookie;
  }

  // The server names the cookie's wire name in base.html: `__Host-ovumcy_tz`
  // under COOKIE_SECURE (WEB-582). Anything else falls back to the base name.
  function timezoneCookieName() {
    var meta = document.querySelector('meta[name="ovumcy-timezone-cookie"]');
    var name = meta ? String(meta.getAttribute("content") || "").trim() : "";
    return name === TIMEZONE_HOST_COOKIE_NAME ? TIMEZONE_HOST_COOKIE_NAME : TIMEZONE_COOKIE_NAME;
  }

  function initClientTimezone() {
    if (!signedInPage()) {
      return;
    }
    var timezone = detectClientTimezone();
    if (!timezone) {
      return;
    }
    window.__ovumcyTimezone = timezone;
    writeClientCookie(timezoneCookieName(), timezone);
  }

  function currentPageLanguage() {
    return (document.documentElement.getAttribute("lang") || "").trim();
  }

  // Set once a response has asked for a full reload. The response has
  // arrived, so whatever its request carried is saved: the leave prompts that
  // guard a save still on the wire stand down for this reload.
  var responseReloadStarted = false;

  // The script's own fetches answer the server's HX-Refresh the way htmx does:
  // the server sends it when another tab has switched the language, and a
  // fragment in that language must not land in this page.
  function reloadOnRefreshHeader(response) {
    var refresh = response && response.headers && typeof response.headers.get === "function"
      ? response.headers.get("HX-Refresh")
      : "";
    if (refresh !== "true") {
      return false;
    }
    responseReloadStarted = true;
    window.location.reload();
    return true;
  }

  function currentClientTimezone() {
    if (!signedInPage()) {
      return "";
    }
    var known = String(window.__ovumcyTimezone || "").trim();
    if (known && isSafeClientTimezone(known)) {
      return known;
    }

    var detected = detectClientTimezone();
    if (detected) {
      window.__ovumcyTimezone = detected;
    }
    return detected;
  }
