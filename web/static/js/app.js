(function () {
  "use strict";

  var PASSWORD_HIDE_ICON = '<svg viewBox="0 0 24 24" class="password-toggle-svg" focusable="false" aria-hidden="true"><path d="M3 3.8 21 20.2" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"></path><path d="M9.9 9.9A3 3 0 0 0 12 15a3 3 0 0 0 2.1-.9" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"></path><path d="M5.5 7.7C4.3 8.7 3.3 10 2.6 12c2.1 3.6 5.6 5.8 9.4 5.8 1.7 0 3.4-.5 4.9-1.4" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"></path><path d="M10.1 6.4c.6-.2 1.2-.2 1.9-.2 3.8 0 7.3 2.2 9.4 5.8-.5.9-1.2 1.8-2 2.6" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"></path></svg>';
  var PASSWORD_SHOW_ICON = '<svg viewBox="0 0 24 24" class="password-toggle-svg" focusable="false" aria-hidden="true"><path d="M2.6 12c2.1-3.6 5.6-5.8 9.4-5.8s7.3 2.2 9.4 5.8c-2.1 3.6-5.6 5.8-9.4 5.8S4.7 15.6 2.6 12Z" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"></path><circle cx="12" cy="12" r="2.6" fill="none" stroke="currentColor" stroke-width="1.8"></circle></svg>';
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
  var TIMEZONE_HEADER_NAME = "X-Ovumcy-Timezone";
  var DAY_FORM_ACCOUNT_HEADER_NAME = "X-Ovumcy-Day-Form-Account";
  var PAGE_LANGUAGE_HEADER_NAME = "X-Ovumcy-Page-Lang";
  var ONCE_TIP_STORAGE_PREFIX = "ovumcy_once_tip:";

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

  function initClientTimezone() {
    if (!signedInPage()) {
      return;
    }
    var timezone = detectClientTimezone();
    if (!timezone) {
      return;
    }
    window.__ovumcyTimezone = timezone;
    writeClientCookie(TIMEZONE_COOKIE_NAME, timezone);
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

  function initAuthPanelTransitions() {
    var panel = document.querySelector("[data-auth-panel]");
    if (!panel) {
      return;
    }

    var prefersReducedMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!prefersReducedMotion) {
      panel.classList.add("auth-panel-transition");
      panel.classList.add("auth-panel-enter");
      window.requestAnimationFrame(function () {
        panel.classList.remove("auth-panel-enter");
      });
    }

    document.addEventListener("click", function (event) {
      var link = closestFromEvent(event, "a[data-auth-switch]");
      if (!link) {
        return;
      }

      if (event.defaultPrevented || !isPrimaryClick(event)) {
        return;
      }
      if (link.getAttribute("target") === "_blank") {
        return;
      }

      var href = (link.getAttribute("href") || "").trim();
      if (!href || prefersReducedMotion) {
        return;
      }

      event.preventDefault();
      panel.classList.add("auth-panel-transition");
      panel.classList.add("auth-panel-exit");
      window.setTimeout(function () {
        window.location.href = href;
      }, 140);
    });
  }

  function passwordToggleIconNode(button) {
    if (!button || !button.querySelector) {
      return null;
    }
    return button.querySelector("[data-password-toggle-icon]");
  }

  function updatePasswordToggleLabel(button, isVisible) {
    var showLabel = button.getAttribute("data-show-label") || "Show password";
    var hideLabel = button.getAttribute("data-hide-label") || "Hide password";
    var iconNode = passwordToggleIconNode(button);
    button.setAttribute("aria-label", isVisible ? hideLabel : showLabel);
    if (iconNode) {
      iconNode.innerHTML = isVisible ? PASSWORD_HIDE_ICON : PASSWORD_SHOW_ICON;
    }
  }

  function attachPasswordToggles(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var buttons = scope.querySelectorAll("[data-password-toggle]");

    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      if (button.dataset.passwordToggleBound === "1") {
        continue;
      }

      var field = button.parentElement ? button.parentElement.querySelector("input[type='password'], input[type='text']") : null;
      if (!field) {
        continue;
      }

      button.dataset.passwordToggleBound = "1";
      updatePasswordToggleLabel(button, field.type === "text");

      button.addEventListener("click", (function (input, toggleButton) {
        return function () {
          var reveal = input.type === "password";
          input.type = reveal ? "text" : "password";
          updatePasswordToggleLabel(toggleButton, reveal);
        };
      })(field, button));
    }
  }

  function initPasswordToggles() {
    attachPasswordToggles(document);
    document.body.addEventListener("htmx:afterSwap", function (event) {
      var target = event && event.detail ? event.detail.target : null;
      attachPasswordToggles(target || document);
    });
  }

  var authEmailLocalPattern = /^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+$/;
  var authEmailDomainLabelPattern = /^[A-Za-z0-9-]+$/;

  function configureEmailField(input) {
    if (!input || input.type !== "email") {
      return;
    }

    input.removeAttribute("pattern");
    input.setAttribute("autocapitalize", "none");
    input.setAttribute("spellcheck", "false");
  }

  function isAuthEmailValueValid(value) {
    var normalized = String(value || "").trim();
    var atIndex;
    var localPart;
    var domainPart;
    var domainLabels;
    var index;
    var label;

    if (!normalized) {
      return true;
    }

    if (/[^\u0021-\u007E]/.test(normalized)) {
      return false;
    }

    atIndex = normalized.indexOf("@");
    if (atIndex <= 0 || atIndex !== normalized.lastIndexOf("@") || atIndex >= normalized.length - 1) {
      return false;
    }

    localPart = normalized.slice(0, atIndex);
    domainPart = normalized.slice(atIndex + 1);
    if (!authEmailLocalPattern.test(localPart)) {
      return false;
    }
    if (localPart.charAt(0) === "." || localPart.charAt(localPart.length - 1) === "." || localPart.indexOf("..") !== -1) {
      return false;
    }

    domainLabels = domainPart.split(".");
    if (domainLabels.length < 2) {
      return false;
    }

    for (index = 0; index < domainLabels.length; index++) {
      label = domainLabels[index];
      if (!label || !authEmailDomainLabelPattern.test(label)) {
        return false;
      }
      if (label.charAt(0) === "-" || label.charAt(label.length - 1) === "-") {
        return false;
      }
    }

    return true;
  }

  function updateFieldValidityMessage(input, requiredMessage, emailMessage) {
    if (!input || typeof input.setCustomValidity !== "function") {
      return;
    }

    input.setCustomValidity("");
    if (!input.validity) {
      return;
    }

    if (input.validity.valueMissing) {
      input.setCustomValidity(requiredMessage);
      return;
    }
    if (input.type === "email" && (input.validity.typeMismatch || !isAuthEmailValueValid(input.value))) {
      input.setCustomValidity(emailMessage);
    }
  }

  function bindRequiredFieldValidation(form, requiredMessage, emailMessage) {
    if (!form) {
      return;
    }

    var fields = form.querySelectorAll("input[required]");
    for (var index = 0; index < fields.length; index++) {
      configureEmailField(fields[index]);
      fields[index].addEventListener("invalid", function () {
        updateFieldValidityMessage(this, requiredMessage, emailMessage);
      });
      fields[index].addEventListener("input", function () {
        this.setCustomValidity("");
      });
      fields[index].addEventListener("blur", function () {
        updateFieldValidityMessage(this, requiredMessage, emailMessage);
      });
    }
  }

  function bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage) {
    if (!form) {
      return;
    }

    bindRequiredFieldValidation(form, requiredMessage, emailMessage);

    form.addEventListener("input", function () {
      clearFormStatus(statusTarget);
      clearAuthServerError(form);
    });

    form.addEventListener("submit", function (event) {
      var invalidField;
      clearFormStatus(statusTarget);
      clearAuthServerError(form);

      invalidField = firstInvalidRequiredField(form, requiredMessage, emailMessage);
      if (!invalidField) {
        return;
      }

      event.preventDefault();
      moveFormStatusTarget(statusTarget, invalidField);
      renderFormStatusError(statusTarget, invalidField.validationMessage || requiredMessage);
      invalidField.focus();
    });
  }

  function renderFormStatusError(target, text) {
    if (!target) {
      return;
    }

    target.textContent = "";
    var block = document.createElement("div");
    block.className = "status-error";
    block.textContent = text;
    target.appendChild(block);
  }

  function statusAnchorForField(field) {
    if (!field) {
      return null;
    }

    if (typeof field.closest === "function") {
      var passwordField = field.closest(".password-field");
      if (passwordField) {
        return passwordField;
      }
    }

    return field;
  }

  function moveFormStatusTarget(target, field) {
    if (!target || !field) {
      return;
    }

    var anchor = statusAnchorForField(field);
    if (!anchor || !anchor.parentNode || typeof anchor.insertAdjacentElement !== "function") {
      return;
    }

    anchor.insertAdjacentElement("afterend", target);
  }

  function clearFormStatus(target) {
    if (!target) {
      return;
    }
    target.textContent = "";
  }

  function clearAuthServerError(form) {
    if (!form || !form.parentNode) {
      return;
    }

    var serverError = form.parentNode.querySelector("[data-auth-server-error]");
    if (serverError) {
      serverError.remove();
    }
  }

  function firstInvalidRequiredField(form, requiredMessage, emailMessage) {
    if (!form || !form.querySelectorAll) {
      return null;
    }

    var fields = form.querySelectorAll("input[required]");
    for (var index = 0; index < fields.length; index++) {
      var field = fields[index];
      updateFieldValidityMessage(field, requiredMessage, emailMessage);
      if (typeof field.checkValidity === "function" && !field.checkValidity()) {
        return field;
      }
    }
    return null;
  }

  var passwordUpperPattern;
  var passwordLowerPattern;
  var passwordDigitPattern;
  try {
    passwordUpperPattern = new RegExp("\\p{Lu}", "u");
    passwordLowerPattern = new RegExp("\\p{Ll}", "u");
    passwordDigitPattern = new RegExp("\\p{Nd}", "u");
  } catch {
    passwordUpperPattern = /[A-Z]/;
    passwordLowerPattern = /[a-z]/;
    passwordDigitPattern = /\d/;
  }

  function passwordStrengthState(password) {
    var value = String(password || "");
    return {
      length: Array.from(value).length >= 8,
      upper: passwordUpperPattern.test(value),
      lower: passwordLowerPattern.test(value),
      digit: passwordDigitPattern.test(value)
    };
  }

  function isPasswordStrengthValid(password) {
    var state = passwordStrengthState(password);
    return state.length && state.upper && state.lower && state.digit;
  }

  function updatePasswordGuidance(guidanceRoot, password) {
    if (!guidanceRoot || !guidanceRoot.querySelectorAll) {
      return;
    }

    var state = passwordStrengthState(password);
    var items = guidanceRoot.querySelectorAll("[data-password-rule-item]");
    for (var index = 0; index < items.length; index++) {
      var item = items[index];
      var rule = String(item.getAttribute("data-password-rule-item") || "");
      var met = !!state[rule];
      item.setAttribute("data-met", met ? "true" : "false");
      item.classList.toggle("password-requirements-item-met", met);
      item.classList.toggle("password-requirements-item-pending", !met);
      var icon = item.querySelector("[data-password-rule-icon]");
      if (icon) {
        icon.textContent = met ? "✓" : "•";
      }
    }
  }

  function stopInvalidSubmit(event) {
    if (!event) {
      return;
    }

    event.preventDefault();
    if (typeof event.stopImmediatePropagation === "function") {
      event.stopImmediatePropagation();
      return;
    }
    if (typeof event.stopPropagation === "function") {
      event.stopPropagation();
    }
  }

  function passwordStrengthErrorMessage(passwordField, weakMessage) {
    var password = String(passwordField && passwordField.value || "");
    if (!password || isPasswordStrengthValid(password)) {
      return "";
    }
    return weakMessage;
  }

  function passwordMismatchErrorMessage(passwordField, confirmField, mismatchMessage) {
    var password = String(passwordField && passwordField.value || "");
    var confirm = String(confirmField && confirmField.value || "");
    if (!password || !confirm || password === confirm) {
      return "";
    }
    return mismatchMessage;
  }

  function bindPasswordFormValidation(options) {
    var form = options && options.form;
    var passwordField = options && options.passwordField;
    var confirmField = options && options.confirmField;
    if (!form || !passwordField || !confirmField) {
      return;
    }

    var requiredMessage = options.requiredMessage || "Please fill out this field.";
    var emailMessage = options.emailMessage || "Please enter a valid email address.";
    var mismatchMessage = options.mismatchMessage || "Passwords do not match.";
    var weakMessage = options.weakMessage || "Use a stronger password.";
    var statusTarget = options.statusTarget || null;
    var guidanceRoot = options.guidanceRoot || null;

    bindRequiredFieldValidation(form, requiredMessage, emailMessage);

    function clearValidationStatus() {
      clearFormStatus(statusTarget);
      clearAuthServerError(form);
    }

    function syncPasswordState() {
      updatePasswordGuidance(guidanceRoot, passwordField.value);
    }

    syncPasswordState();

    passwordField.addEventListener("input", function () {
      clearValidationStatus();
      syncPasswordState();
    });
    confirmField.addEventListener("input", clearValidationStatus);
    form.addEventListener("input", function () {
      clearValidationStatus();
    });

    form.addEventListener("submit", function (event) {
      var invalidField;
      var weakPasswordError;
      var mismatchError;

      clearValidationStatus();
      syncPasswordState();

      invalidField = firstInvalidRequiredField(form, requiredMessage, emailMessage);
      if (invalidField) {
        stopInvalidSubmit(event);
        moveFormStatusTarget(statusTarget, invalidField);
        renderFormStatusError(statusTarget, invalidField.validationMessage || requiredMessage);
        invalidField.focus();
        return;
      }

      weakPasswordError = passwordStrengthErrorMessage(passwordField, weakMessage);
      if (weakPasswordError) {
        stopInvalidSubmit(event);
        moveFormStatusTarget(statusTarget, passwordField);
        renderFormStatusError(statusTarget, weakPasswordError);
        focusLoginPasswordField(passwordField);
        return;
      }

      mismatchError = passwordMismatchErrorMessage(passwordField, confirmField, mismatchMessage);
      if (!mismatchError) {
        return;
      }

      stopInvalidSubmit(event);
      moveFormStatusTarget(statusTarget, confirmField);
      renderFormStatusError(statusTarget, mismatchError);
      focusLoginPasswordField(confirmField);
    }, true);
  }

  function initLoginValidation() {
    var form = document.getElementById("login-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var statusTarget = document.getElementById("login-client-status");
    bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage);
  }

  function initForgotPasswordValidation() {
    var form = document.getElementById("forgot-password-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var statusTarget = document.getElementById("forgot-password-client-status");
    bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage);
  }

  function initRegisterValidation() {
    var form = document.getElementById("register-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var mismatchMessage = form.getAttribute("data-password-mismatch-message") || "Passwords do not match.";
    var weakMessage = form.getAttribute("data-weak-password-message") || "Use a stronger password.";

    var passwordField = document.getElementById("register-password");
    var confirmField = document.getElementById("register-confirm-password");
    if (!passwordField || !confirmField) {
      return;
    }

    var statusTarget = document.getElementById("register-client-status");
    bindPasswordFormValidation({
      form: form,
      passwordField: passwordField,
      confirmField: confirmField,
      statusTarget: statusTarget,
      guidanceRoot: form.querySelector("[data-password-guidance]"),
      requiredMessage: requiredMessage,
      emailMessage: emailMessage,
      mismatchMessage: mismatchMessage,
      weakMessage: weakMessage
    });
  }

  function initSettingsPasswordValidation() {
    var form = document.getElementById("settings-change-password-form");
    if (!form) {
      return;
    }

    var passwordField = document.getElementById("settings-new-password");
    var confirmField = document.getElementById("settings-confirm-password");
    if (!passwordField || !confirmField) {
      return;
    }

    bindPasswordFormValidation({
      form: form,
      passwordField: passwordField,
      confirmField: confirmField,
      statusTarget: document.getElementById("settings-change-password-status"),
      guidanceRoot: form.querySelector("[data-password-guidance]"),
      requiredMessage: form.getAttribute("data-required-message") || "Please fill out this field.",
      mismatchMessage: form.getAttribute("data-password-mismatch-message") || "Passwords do not match.",
      weakMessage: form.getAttribute("data-weak-password-message") || "Use a stronger password."
    });
  }

  function isTruthyDataValue(raw) {
    var normalized = String(raw || "").trim().toLowerCase();
    return normalized === "1" || normalized === "true" || normalized === "yes";
  }

  function focusLoginPasswordField(input) {
    if (!input || typeof input.focus !== "function") {
      return;
    }
    input.focus();

    if (typeof input.setSelectionRange !== "function") {
      return;
    }
    var end = String(input.value || "").length;
    input.setSelectionRange(end, end);
  }

  function initLoginErrorFocus() {
    var form = document.getElementById("login-form");
    if (!form) {
      return;
    }

    var passwordField = document.getElementById("login-password");
    if (!passwordField) {
      return;
    }

    var hasError = isTruthyDataValue(form.getAttribute("data-login-has-error"));

    if (!hasError) {
      return;
    }

    focusLoginPasswordField(passwordField);
  }

  function initResetPasswordValidation() {
    var form = document.getElementById("reset-password-form");
    if (!form) {
      return;
    }

    form.addEventListener("input", function () {
      clearAuthServerError(form);
    });
  }

  function initConfirmModal() {
    var modal = document.getElementById("confirm-modal");
    var messageNode = document.getElementById("confirm-modal-message");
    var cancelButton = document.getElementById("confirm-modal-cancel");
    var acceptButton = document.getElementById("confirm-modal-accept");
    if (!modal || !messageNode || !cancelButton || !acceptButton) {
      return;
    }

    var pendingResolve = null;
    var previouslyFocused = null;

    function closeConfirm(accepted) {
      if (!pendingResolve) {
        return;
      }
      var resolve = pendingResolve;
      pendingResolve = null;
      modal.classList.add("hidden");
      modal.setAttribute("aria-hidden", "true");
      if (previouslyFocused && typeof previouslyFocused.focus === "function" && document.contains(previouslyFocused)) {
        previouslyFocused.focus();
      }
      previouslyFocused = null;
      resolve(accepted);
    }

    function openConfirm(question, acceptLabel) {
      if (pendingResolve) {
        pendingResolve(false);
        pendingResolve = null;
      }

      previouslyFocused = document.activeElement && document.activeElement !== document.body
        ? document.activeElement
        : null;

      messageNode.textContent = question || "";
      cancelButton.textContent = document.body.getAttribute("data-confirm-cancel") || "Cancel";
      acceptButton.textContent = acceptLabel || document.body.getAttribute("data-confirm-delete") || "Delete";
      modal.classList.remove("hidden");
      modal.setAttribute("aria-hidden", "false");
      cancelButton.focus();

      return new Promise(function (resolve) {
        pendingResolve = resolve;
      });
    }

    window.__ovumcyOpenConfirm = openConfirm;

    cancelButton.addEventListener("click", function () {
      closeConfirm(false);
    });

    acceptButton.addEventListener("click", function () {
      closeConfirm(true);
    });

    modal.addEventListener("click", function (event) {
      if (event.target === modal) {
        closeConfirm(false);
      }
    });

    document.addEventListener("keydown", function (event) {
      if (event.key === "Escape") {
        closeConfirm(false);
        return;
      }

      if (event.key !== "Tab" || !pendingResolve) {
        return;
      }

      // The dialog exposes exactly two focusable controls, so the trap
      // cycles between them; anything outside the modal re-enters at the
      // edge matching the tab direction.
      var first = cancelButton;
      var last = acceptButton;
      var active = document.activeElement;
      if (event.shiftKey) {
        if (active === first || !modal.contains(active)) {
          event.preventDefault();
          last.focus();
        }
        return;
      }
      if (active === last || !modal.contains(active)) {
        event.preventDefault();
        first.focus();
      }
    });

    document.body.addEventListener("htmx:confirm", function (event) {
      if (!event || !event.detail || !event.detail.question) {
        return;
      }

      var source = event.detail.elt || event.target;
      if (!source || !source.getAttribute) {
        return;
      }
      // 22b-clear-data-confirm.js checks the password before this confirm opens.
      if (source.hasAttribute("data-password-precheck-action")) {
        return;
      }

      var acceptLabel = source.getAttribute("data-confirm-accept") || "";
      event.preventDefault();
      openConfirm(event.detail.question, acceptLabel).then(function (confirmed) {
        if (confirmed) {
          event.detail.issueRequest(true);
        }
      });
    });

    document.addEventListener("submit", function (event) {
      var form = event.target;
      if (!form || !form.matches || !form.matches("form[data-confirm]")) {
        return;
      }

      if (form.dataset.confirmBypass === "1") {
        form.dataset.confirmBypass = "";
        return;
      }

      event.preventDefault();
      openConfirm(form.getAttribute("data-confirm") || "", form.getAttribute("data-confirm-accept") || "").then(function (confirmed) {
        if (!confirmed) {
          return;
        }
        form.dataset.confirmBypass = "1";
        if (typeof form.requestSubmit === "function") {
          form.requestSubmit();
          return;
        }
        form.submit();
      });
    });
  }

  function clearDataStatusTarget(form) {
    if (!form || !form.getAttribute) {
      return null;
    }

    var selector = String(form.getAttribute("data-clear-data-status-target") || "").trim();
    return selector ? document.querySelector(selector) : null;
  }

  function openClearDataConfirm(question, acceptLabel) {
    if (typeof window.__ovumcyOpenConfirm === "function") {
      return window.__ovumcyOpenConfirm(question, acceptLabel);
    }
    return Promise.resolve(window.confirm(question));
  }

  function encodeFormForRequest(form) {
    var params = new URLSearchParams();
    var formData = new FormData(form);

    formData.forEach(function (value, key) {
      // The delete form's method override would turn the pre-check POST into
      // a DELETE of the account route it is meant to precede.
      if (key === "_method") {
        return;
      }
      if (typeof value === "string") {
        params.append(key, value);
      }
    });

    return params.toString();
  }

  // Asks the password pre-check before an irreversible confirm opens, so a
  // wrong password is reported inline and the modal never asks about an action
  // that would be refused. Resolves true only on a 2xx answer.
  function validateSettingsPassword(form, validateAction, statusTarget, messages) {
    clearFormStatus(statusTarget);

    return fetch(validateAction, {
      method: "POST",
      credentials: "same-origin",
      headers: {
        Accept: "application/json",
        "Content-Type": "application/x-www-form-urlencoded; charset=UTF-8"
      },
      body: encodeFormForRequest(form)
    })
      .then(function (response) {
        if (response.ok) {
          return true;
        }

        return response.json()
          .catch(function () {
            return null;
          })
          .then(function (payload) {
            var errorCode = payload && payload.error ? String(payload.error) : "";
            var message = messages.requestFailed;
            // The re-auth budget answers 429 whatever the body says; the
            // status, not the parsed envelope, is what decides it.
            if (response.status === 429) {
              message = messages.tooManyRequests;
            } else if (errorCode === "invalid password") {
              message = messages.invalidPassword;
            }
            if (statusTarget) {
              renderErrorStatus(statusTarget, message);
            }
            return false;
          });
      })
      .catch(function () {
        if (statusTarget) {
          renderErrorStatus(statusTarget, messages.requestFailed);
        }
        return false;
      });
  }

  function passwordPrecheckMessages(form, invalidAttr, failedAttr, tooManyAttr) {
    var requestFailed = String(form.getAttribute(failedAttr) || "Request failed. Please try again.");
    return {
      invalidPassword: String(form.getAttribute(invalidAttr) || "Invalid password."),
      requestFailed: requestFailed,
      tooManyRequests: String(form.getAttribute(tooManyAttr) || requestFailed)
    };
  }

  function passwordPrecheckStatusTarget(form) {
    var selector = String(form.getAttribute("data-password-precheck-status-target") || "").trim();
    return selector ? document.querySelector(selector) : null;
  }

  function initClearDataPasswordConfirmation() {
    document.addEventListener("input", function (event) {
      var field = event.target;
      if (!field || !field.matches || !field.form) {
        return;
      }

      var form = field.form;
      if (field.matches("#settings-clear-data-password") && form.matches("form[data-clear-data-verify-form]")) {
        clearFormStatus(clearDataStatusTarget(form));
        return;
      }
      if (field.matches("input[type=password]") && form.matches("form[data-password-precheck-action]")) {
        clearFormStatus(passwordPrecheckStatusTarget(form));
      }
    });

    document.addEventListener("submit", function (event) {
      var form = event.target;
      var validateAction;

      if (!form || !form.matches || !form.matches("form[data-clear-data-verify-form]")) {
        return;
      }

      if (form.dataset.clearDataConfirmBypass === "1") {
        form.dataset.clearDataConfirmBypass = "";
        return;
      }

      validateAction = String(form.getAttribute("data-clear-data-validate-action") || "").trim();
      if (!validateAction) {
        return;
      }

      event.preventDefault();
      validateSettingsPassword(form, validateAction, clearDataStatusTarget(form), passwordPrecheckMessages(form, "data-clear-data-invalid-password", "data-clear-data-request-failed", "data-clear-data-too-many"))
        .then(function (validated) {
          if (!validated) {
            return;
          }

          return openClearDataConfirm(
            String(form.getAttribute("data-clear-data-confirm-message") || ""),
            String(form.getAttribute("data-clear-data-confirm-accept") || "")
          ).then(function (confirmed) {
            if (!confirmed) {
              return;
            }

            form.dataset.clearDataConfirmBypass = "1";
            if (typeof form.requestSubmit === "function") {
              form.requestSubmit();
              return;
            }
            form.submit();
          });
        });
    });

    // An hx-confirm form that names a password pre-check (delete account)
    // validates the password first; the generic htmx:confirm handler in
    // 22-confirm-modal.js leaves such a form to this one.
    document.body.addEventListener("htmx:confirm", function (event) {
      var source = event && event.detail ? (event.detail.elt || event.target) : null;
      var validateAction;

      if (!source || !source.matches || !source.matches("form[data-password-precheck-action]") || !event.detail.question) {
        return;
      }

      validateAction = String(source.getAttribute("data-password-precheck-action") || "").trim();
      event.preventDefault();
      // One pre-check and one confirm at a time: a second click while either
      // is open would otherwise queue a second DELETE behind the first.
      if (source.dataset.passwordPrecheckPending === "1") {
        return;
      }
      source.dataset.passwordPrecheckPending = "1";
      validateSettingsPassword(source, validateAction, passwordPrecheckStatusTarget(source), passwordPrecheckMessages(source, "data-password-precheck-invalid-password", "data-password-precheck-request-failed", "data-password-precheck-too-many"))
        .then(function (validated) {
          if (!validated) {
            return false;
          }
          return openClearDataConfirm(event.detail.question, source.getAttribute("data-confirm-accept") || "");
        })
        .then(function (confirmed) {
          source.dataset.passwordPrecheckPending = "";
          if (confirmed) {
            event.detail.issueRequest(true);
          }
        });
    });
  }

  function formatCycleStartMessage(template, replacements) {
    var result = String(template || "");
    for (var index = 0; index < replacements.length; index++) {
      result = result.replace(/%[sd]/, String(replacements[index] || ""));
    }
    return result;
  }

  function openCycleStartConfirm(question, acceptLabel) {
    if (typeof window.__ovumcyOpenConfirm === "function") {
      return window.__ovumcyOpenConfirm(question, acceptLabel);
    }
    return Promise.resolve(window.confirm(question));
  }

  function findCycleStartPolicyNode(form) {
    if (!form || !form.parentElement || !form.parentElement.querySelector) {
      return null;
    }
    return form.parentElement.querySelector("[data-cycle-start-policy]");
  }

  function readCycleStartPolicy(form) {
    var policyNode = findCycleStartPolicyNode(form);
    var shortGap;
    if (!policyNode) {
      return null;
    }

    shortGap = parseInt(policyNode.getAttribute("data-cycle-start-short-gap") || "0", 10);
    if (!isFinite(shortGap)) {
      shortGap = 0;
    }

    return {
      hasConflict: policyNode.getAttribute("data-cycle-start-conflict") === "true",
      conflictDate: String(policyNode.getAttribute("data-cycle-start-conflict-date") || ""),
      targetDate: String(policyNode.getAttribute("data-cycle-start-target-date") || ""),
      shortGap: shortGap,
      previousDate: String(policyNode.getAttribute("data-cycle-start-previous-date") || ""),
      replaceMessage: String(policyNode.getAttribute("data-cycle-start-replace-message") || ""),
      replaceAccept: String(policyNode.getAttribute("data-cycle-start-replace-accept") || ""),
      shortGapMessage: String(policyNode.getAttribute("data-cycle-start-short-gap-message") || ""),
      shortGapAccept: String(policyNode.getAttribute("data-cycle-start-short-gap-accept") || "")
    };
  }

  function setCycleStartHiddenValue(form, selector, value) {
    var input = form.querySelector(selector);
    if (!input) {
      return;
    }
    input.value = value ? "true" : "false";
  }

  function submitCycleStartForm(form) {
    if (!form) {
      return;
    }

    form.dataset.cycleStartConfirmBypass = "1";
    if (typeof form.requestSubmit === "function") {
      form.requestSubmit();
      return;
    }
    form.submit();
  }

  function bindCycleStartConfirmForms() {
    document.addEventListener("submit", function (event) {
      var form = event.target;
      var policy;
      if (!form || !form.matches || !form.matches("form[data-cycle-start-confirm-form]")) {
        return;
      }

      if (typeof window.__ovumcyMaybeAcknowledgePeriodTip === "function") {
        window.__ovumcyMaybeAcknowledgePeriodTip(form);
      }

      if (form.dataset.cycleStartConfirmBypass === "1") {
        form.dataset.cycleStartConfirmBypass = "";
        return;
      }

      policy = readCycleStartPolicy(form);
      if (!policy || (!policy.hasConflict && policy.shortGap <= 0)) {
        return;
      }

      event.preventDefault();
      event.stopImmediatePropagation();
      setCycleStartHiddenValue(form, "[data-cycle-start-replace-input]", false);
      setCycleStartHiddenValue(form, "[data-cycle-start-uncertain-input]", false);

      Promise.resolve()
        .then(function () {
          if (!policy.hasConflict) {
            return true;
          }
          return openCycleStartConfirm(
            formatCycleStartMessage(policy.replaceMessage, [policy.conflictDate, policy.targetDate]),
            policy.replaceAccept
          ).then(function (confirmed) {
            if (confirmed) {
              setCycleStartHiddenValue(form, "[data-cycle-start-replace-input]", true);
            }
            return confirmed;
          });
        })
        .then(function (confirmed) {
          if (!confirmed || policy.shortGap <= 0) {
            return confirmed;
          }
          return openCycleStartConfirm(
            formatCycleStartMessage(policy.shortGapMessage, [policy.shortGap, policy.previousDate]),
            policy.shortGapAccept
          ).then(function (shortGapConfirmed) {
            if (shortGapConfirmed) {
              setCycleStartHiddenValue(form, "[data-cycle-start-uncertain-input]", true);
            }
            return shortGapConfirmed;
          });
        })
        .then(function (confirmed) {
          if (!confirmed) {
            return;
          }
          submitCycleStartForm(form);
        });
    }, true);
  }

  // The server writes data-period-off-confirm onto a day form's period toggle
  // only when un-ticking it reaches past that day (services.PeriodOffEffect).
  // The un-ticking click is held back before the box changes, so a declined
  // question leaves no input or change event behind and the day forms mark
  // nothing for saving; an accepted one un-ticks the box with both events.
  function bindPeriodOffConfirm() {
    document.addEventListener("click", function (event) {
      var toggle = event.target;
      if (!toggle || !toggle.matches || !toggle.matches("input[data-period-toggle][data-period-off-confirm]")) {
        return;
      }
      // The click has already flipped the box: still ticked means it was ticking.
      if (toggle.checked) {
        return;
      }
      event.preventDefault();
      openCycleStartConfirm(
        toggle.getAttribute("data-period-off-confirm") || "",
        toggle.getAttribute("data-period-off-confirm-accept") || ""
      ).then(function (confirmed) {
        if (!confirmed || !toggle.checked || !document.contains(toggle)) {
          return;
        }
        toggle.checked = false;
        toggle.dispatchEvent(new Event("input", { bubbles: true }));
        toggle.dispatchEvent(new Event("change", { bubbles: true }));
      });
    }, true);
  }

  // A day save answers with the question the saved day's toggle asks from then
  // on (X-Ovumcy-Period-Off-Confirm, empty when it asks nothing): both day forms
  // stay open after a save, so the question they were rendered with goes stale.
  // An answer without the header leaves that question as it is.
  // X-Ovumcy-Period-Off-Confirm-Key, its stable key, follows the question into
  // data-period-off-confirm-key.
  function applyPeriodOffConfirmHeader(form, raw, key) {
    var toggle = form && form.querySelector ? form.querySelector("input[data-period-toggle]") : null;
    var question;
    if (!toggle || raw === null || raw === undefined) {
      return;
    }
    question = window.__ovumcyDecodeResponseNoticeHeader(raw);
    if (question) {
      toggle.setAttribute("data-period-off-confirm", question);
      if (key) {
        toggle.setAttribute("data-period-off-confirm-key", key);
      } else {
        toggle.removeAttribute("data-period-off-confirm-key");
      }
    } else {
      toggle.removeAttribute("data-period-off-confirm");
      toggle.removeAttribute("data-period-off-confirm-key");
    }
  }

  window.__ovumcyApplyPeriodOffConfirmHeader = applyPeriodOffConfirmHeader;

  var PWA_INSTALL_DISMISS_STORAGE_KEY = "ovumcy_pwa_install_hidden_v1";
  var PWA_INSTALL_FALLBACK_DELAY_MS = 1200;

  var pwaInstallDeferredEvent = null;
  var pwaInstallFallbackTimer = 0;
  var pwaInstallSubscribers = [];
  // `dismissed` hides the one-time mobile offer only. Availability survives it so
  // the settings entry can still install after the offer has been dismissed.
  var pwaInstallState = {
    available: false,
    busy: false,
    dismissed: false,
    installed: false,
    mode: ""
  };

  function readLocalStorageValue(key) {
    if (!key) {
      return "";
    }
    try {
      return String(window.localStorage.getItem(key) || "");
    } catch {
      return "";
    }
  }

  function writeLocalStorageValue(key, value) {
    if (!key) {
      return;
    }
    try {
      window.localStorage.setItem(key, String(value || ""));
    } catch {
      // Ignore storage quota and privacy mode errors.
    }
  }

  function removeLocalStorageValue(key) {
    if (!key) {
      return;
    }
    try {
      window.localStorage.removeItem(key);
    } catch {
      // Ignore storage cleanup failures.
    }
  }

  function wasPWAInstallDismissed() {
    return readLocalStorageValue(PWA_INSTALL_DISMISS_STORAGE_KEY) === "1";
  }

  function storePWAInstallDismissed() {
    writeLocalStorageValue(PWA_INSTALL_DISMISS_STORAGE_KEY, "1");
  }

  function clearPWAInstallDismissed() {
    removeLocalStorageValue(PWA_INSTALL_DISMISS_STORAGE_KEY);
  }

  function isStandalonePWA() {
    if (window.matchMedia && window.matchMedia("(display-mode: standalone)").matches) {
      return true;
    }
    return window.navigator && window.navigator.standalone === true;
  }

  function pwaUserAgent() {
    if (!window.navigator) {
      return "";
    }
    return String(window.navigator.userAgent || window.navigator.vendor || "").toLowerCase();
  }

  function isIOSDevice() {
    var ua = pwaUserAgent();
    if (/iphone|ipad|ipod/.test(ua)) {
      return true;
    }
    return !!(window.navigator && window.navigator.platform === "MacIntel" && window.navigator.maxTouchPoints > 1);
  }

  function isLikelyMobileClient() {
    if (window.matchMedia) {
      if (window.matchMedia("(max-width: 640px)").matches) {
        return true;
      }
      if (window.matchMedia("(pointer: coarse)").matches && window.matchMedia("(max-width: 900px)").matches) {
        return true;
      }
    }

    return /android|iphone|ipad|ipod|mobile/.test(pwaUserAgent());
  }

  function clonePWAInstallState() {
    return {
      available: !!pwaInstallState.available,
      busy: !!pwaInstallState.busy,
      dismissed: !!pwaInstallState.dismissed,
      installed: !!pwaInstallState.installed,
      mode: String(pwaInstallState.mode || "")
    };
  }

  function emitPWAInstallState() {
    var snapshot = clonePWAInstallState();
    for (var index = 0; index < pwaInstallSubscribers.length; index++) {
      pwaInstallSubscribers[index](snapshot);
    }
  }

  function setPWAInstallState(nextState) {
    var safeState = nextState || {};
    pwaInstallState.available = !!safeState.available;
    pwaInstallState.busy = !!safeState.busy;
    pwaInstallState.dismissed = !!safeState.dismissed;
    pwaInstallState.installed = !!safeState.installed;
    pwaInstallState.mode = String(safeState.mode || "");
    emitPWAInstallState();
  }

  function clearPWAInstallFallbackTimer() {
    if (!pwaInstallFallbackTimer) {
      return;
    }
    window.clearTimeout(pwaInstallFallbackTimer);
    pwaInstallFallbackTimer = 0;
  }

  // A dismissed offer no longer suppresses the fallback or the deferred prompt:
  // both keep resolving so the settings entry can describe (and, where the browser
  // supports it, run) the install. Only the mobile offer reads `dismissed`.
  function schedulePWAInstallFallback() {
    if (isStandalonePWA()) {
      return;
    }

    clearPWAInstallFallbackTimer();
    pwaInstallFallbackTimer = window.setTimeout(function () {
      if (pwaInstallDeferredEvent || isStandalonePWA()) {
        return;
      }

      if (isIOSDevice()) {
        setPWAInstallState({
          available: true,
          busy: false,
          dismissed: wasPWAInstallDismissed(),
          installed: false,
          mode: "ios"
        });
        return;
      }

      if (isLikelyMobileClient()) {
        setPWAInstallState({
          available: true,
          busy: false,
          dismissed: wasPWAInstallDismissed(),
          installed: false,
          mode: "menu"
        });
      }
    }, PWA_INSTALL_FALLBACK_DELAY_MS);
  }

  function dismissPWAInstallOffer() {
    clearPWAInstallFallbackTimer();
    storePWAInstallDismissed();
    setPWAInstallState({
      available: pwaInstallState.available,
      busy: false,
      dismissed: true,
      installed: pwaInstallState.installed,
      mode: pwaInstallState.mode
    });
  }

  function markPWAInstalled() {
    pwaInstallDeferredEvent = null;
    clearPWAInstallFallbackTimer();
    clearPWAInstallDismissed();
    setPWAInstallState({
      available: false,
      busy: false,
      dismissed: false,
      installed: true,
      mode: ""
    });
  }

  function handleBeforeInstallPrompt(event) {
    if (!event) {
      return;
    }
    if (isStandalonePWA()) {
      return;
    }

    if (typeof event.preventDefault === "function") {
      event.preventDefault();
    }
    pwaInstallDeferredEvent = event;
    clearPWAInstallFallbackTimer();
    setPWAInstallState({
      available: true,
      busy: false,
      dismissed: wasPWAInstallDismissed(),
      installed: false,
      mode: "prompt"
    });
  }

  function initPWAInstallPrompt() {
    if (window.__ovumcyPWAInstallInitialized) {
      return;
    }
    window.__ovumcyPWAInstallInitialized = true;

    window.addEventListener("beforeinstallprompt", handleBeforeInstallPrompt);
    window.addEventListener("appinstalled", markPWAInstalled);

    setPWAInstallState({
      available: false,
      busy: false,
      dismissed: wasPWAInstallDismissed(),
      installed: isStandalonePWA(),
      mode: ""
    });

    schedulePWAInstallFallback();
  }

  function requestPWAInstallation() {
    if (!pwaInstallDeferredEvent || typeof pwaInstallDeferredEvent.prompt !== "function") {
      return Promise.resolve(false);
    }

    var installEvent = pwaInstallDeferredEvent;
    setPWAInstallState({
      available: true,
      busy: true,
      dismissed: pwaInstallState.dismissed,
      installed: false,
      mode: "prompt"
    });

    return Promise.resolve(installEvent.prompt())
      .catch(function () {
        return null;
      })
      .then(function () {
        return installEvent.userChoice;
      })
      .catch(function () {
        return { outcome: "dismissed" };
      })
      .then(function (choice) {
        var outcome = choice && choice.outcome ? String(choice.outcome) : "dismissed";
        pwaInstallDeferredEvent = null;

        if (outcome === "accepted") {
          markPWAInstalled();
          return true;
        }

        // The browser consumed the deferred event, so nothing can be prompted
        // again on this page load; a reload re-arms `beforeinstallprompt` and the
        // settings entry with it.
        storePWAInstallDismissed();
        setPWAInstallState({
          available: false,
          busy: false,
          dismissed: true,
          installed: false,
          mode: ""
        });
        return false;
      });
  }

  function subscribePWAInstallState(listener) {
    if (typeof listener !== "function") {
      return function () {};
    }

    pwaInstallSubscribers.push(listener);
    listener(clonePWAInstallState());

    return function () {
      pwaInstallSubscribers = pwaInstallSubscribers.filter(function (candidate) {
        return candidate !== listener;
      });
    };
  }

  var TIMEZONE_SYNC_URL = "/api/v1/users/current/timezone";
  var TIMEZONE_SYNC_STORAGE_KEY = "ovumcy_tz_synced";

  function csrfTokenFromMeta() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (!meta) {
      return "";
    }
    return String(meta.getAttribute("content") || "").trim();
  }

  // isAuthenticatedOwnerPage reports whether the current page belongs to a
  // signed-in owner. The base layout renders the data-persisted-timezone
  // attribute ONLY when a CurrentUser is present, so its mere presence is the
  // authenticated-owner marker. Auth/anonymous pages (login, register,
  // forgot-password) omit it entirely — even though they still render the
  // csrf-token meta — so the sync must never fire there. This also keeps the
  // sync POST off /api/v1/users/current/timezone on the register page, where an
  // e2e guard asserts zero requests to /api/v1/users.
  function isAuthenticatedOwnerPage() {
    var body = document.body;
    return !!(body && typeof body.hasAttribute === "function" && body.hasAttribute("data-persisted-timezone"));
  }

  function persistedTimezone() {
    var body = document.body;
    if (!body || typeof body.getAttribute !== "function") {
      return "";
    }
    return String(body.getAttribute("data-persisted-timezone") || "").trim();
  }

  function accountBindingFromBody() {
    var body = document.body;
    if (!body || typeof body.getAttribute !== "function") {
      return "";
    }
    return String(body.getAttribute("data-account-binding") || "").trim();
  }

  // The mark names the account the page was rendered for: a sign-out keeps the
  // tab's sessionStorage, and a zone-only mark let the next account in the tab
  // skip its own sync and keep an empty stored zone. One key, so a later
  // account's mark replaces the previous one.
  function timezoneSyncMark(zone) {
    var binding = accountBindingFromBody();
    return binding ? binding + " " + zone : zone;
  }

  // The onboarding gate refuses this endpoint until onboarding completes; the
  // dashboard reached afterwards performs the sync.
  function isOnboardingPendingPage() {
    var body = document.body;
    return !!(body && typeof body.hasAttribute === "function" && body.hasAttribute("data-onboarding-pending"));
  }

  function markTimezoneSynced(mark) {
    try {
      window.sessionStorage.setItem(TIMEZONE_SYNC_STORAGE_KEY, mark);
    } catch {
      // Ignore storage quota / privacy-mode errors: a failed mark only means we
      // may retry the (idempotent, no-op-on-unchanged) sync later this session.
    }
  }

  function alreadySyncedThisSession(mark) {
    try {
      return window.sessionStorage.getItem(TIMEZONE_SYNC_STORAGE_KEY) === mark;
    } catch {
      return false;
    }
  }

  // syncClientTimezone POSTs the browser-detected IANA timezone to the dedicated
  // owner endpoint, but only when it is safe, differs from the value the server
  // already persisted, and has not already been synced this session (an empty
  // stored zone always syncs: see the mark check below). It attaches
  // the CSRF token via the X-CSRF-Token header (the ovumcy_csrf cookie is
  // HttpOnly and unreadable from JS; the token is mirrored into the csrf-token
  // meta tag — the same source the htmx CSRF hook uses). It fails silently: a
  // background preference sync must never surface an error to the owner.
  function syncClientTimezone() {
    if (typeof window.fetch !== "function") {
      return;
    }

    // Only ever run for a signed-in owner on a normal app page. On auth pages
    // (login/register/forgot-password) there is no owner to sync for, and firing
    // a POST to /api/v1/users/current/timezone there would both 401 and be
    // miscounted by the register-flow e2e guard (it watches /api/v1/users).
    if (!isAuthenticatedOwnerPage() || isOnboardingPendingPage()) {
      return;
    }

    var detected = currentClientTimezone();
    if (!detected || !isSafeClientTimezone(detected)) {
      return;
    }

    // Defense in depth: the csrf token is required to POST anyway.
    var token = csrfTokenFromMeta();
    if (!token) {
      return;
    }

    // The mark only stops re-posting while the server holds a zone that differs
    // from the detected one (an alias it canonicalised). An empty stored zone is
    // what every server-side reset leaves (clear-data, a fresh account), and the
    // tab's sessionStorage outlives it, so an empty zone always syncs.
    var persisted = persistedTimezone();
    var mark = timezoneSyncMark(detected);
    if (detected === persisted || (persisted !== "" && alreadySyncedThisSession(mark))) {
      return;
    }

    // Mark before the request so a slow round-trip cannot double-fire from a
    // rapid second navigation; the endpoint is idempotent regardless.
    markTimezoneSynced(mark);

    var body = new URLSearchParams();
    body.set("timezone", detected);

    // The write names the account the page was rendered for. The sync runs when
    // a page loads, but a page restored from the back-forward cache or a tab
    // session keeps the account it was rendered for after another one signs in,
    // and the zone decides which calendar day that second account's predictions
    // and reminders land on. The header is always sent: a layout that lost the
    // attribute is refused by the server rather than syncing unbound.
    var headers = {
      "Content-Type": "application/x-www-form-urlencoded",
      "X-CSRF-Token": token,
      "X-Requested-With": "XMLHttpRequest"
    };
    headers[DAY_FORM_ACCOUNT_HEADER_NAME] = accountBindingFromBody();

    window.fetch(TIMEZONE_SYNC_URL, {
      method: "POST",
      credentials: "same-origin",
      headers: headers,
      body: body.toString()
    }).then(function (response) {
      if (response && response.ok) {
        return;
      }
      // Non-2xx: drop the session mark so a later navigation can retry.
      try {
        window.sessionStorage.removeItem(TIMEZONE_SYNC_STORAGE_KEY);
      } catch {
        // Ignore storage errors.
      }
    }).catch(function () {
      // Network failure: fail silently, allow a later retry.
      try {
        window.sessionStorage.removeItem(TIMEZONE_SYNC_STORAGE_KEY);
      } catch {
        // Ignore storage errors.
      }
    });
  }

  // The status island is not always the swap target. A settings section that
  // replaces itself (hx-swap="outerHTML" onto the card) targets the card, and the
  // island lives inside it — so every handler below resolves the container rather
  // than testing the target's own class. Before this, a card-level swap silently
  // skipped the toast, the auto-clear AND the error rendering: the request
  // succeeded or failed and the page said nothing either way.
  //
  // A host can hold more than one island (the egress card has one beside the
  // webhook Save and one beside the feed buttons). `source` is the element that
  // made the request; when it sits inside a [data-status-island-group] whose
  // own .save-status lies in the resolved host, that island wins, so the order
  // of the islands in the card does not matter.
  function requestSourceFromEvent(event) {
    var detail = event ? event.detail : null;
    if (detail && detail.elt) {
      return detail.elt;
    }
    return getEventTarget(event);
  }

  function statusContainerFor(target, source) {
    var resolved = resolveStatusContainer(target);
    if (!resolved || !source || !source.closest) {
      return resolved;
    }
    var group = source.closest("[data-status-island-group]");
    var host = resolved.closest ? resolved.closest("[data-status-island-host]") : null;
    if (!group || !host) {
      return resolved;
    }
    if (!host.contains(group)) {
      // A card that replaced itself took the requesting element with it, so
      // after the swap the source's group is the OLD one; find the new group of
      // the same name in the card that arrived.
      group = sameNamedIslandGroup(host, group.getAttribute("data-status-island-group"));
      if (!group) {
        return resolved;
      }
    }
    return group.querySelector(".save-status") || resolved;
  }

  function sameNamedIslandGroup(host, name) {
    if (!name) {
      return null;
    }
    var groups = host.querySelectorAll("[data-status-island-group]");
    for (var index = 0; index < groups.length; index += 1) {
      if (groups[index].getAttribute("data-status-island-group") === name) {
        return groups[index];
      }
    }
    return null;
  }

  function resolveStatusContainer(target) {
    if (!target || !target.classList) {
      return null;
    }
    if (target.classList.contains("save-status")) {
      return target;
    }
    // Otherwise the island belongs to the nearest element that DECLARES itself
    // its host — the element itself when it is one, else the closest such
    // ancestor. Both directions are needed: a card that replaces itself is the
    // swap target on success, while an error carries whichever element htmx
    // resolved for the request, which can be inside the card. Walking ancestors
    // rather than searching the document is what keeps a webhook error out of
    // the symptoms card: the settings page carries several islands and a bare
    // descendant search would return whichever came first.
    var surface =
      target.hasAttribute && target.hasAttribute("data-status-island-host")
        ? target
        : target.closest
          ? target.closest("[data-status-island-host]")
          : null;
    if (!surface || !surface.querySelector) {
      return null;
    }
    return surface.querySelector(".save-status");
  }

  function renderErrorStatus(target, text) {
    target.textContent = "";
    var block = document.createElement("div");
    block.className = "status-error";
    block.textContent = text;
    target.appendChild(block);
  }

  function createToastStack() {
    var existing = document.querySelector(".toast-stack");
    if (existing) {
      return existing;
    }
    var stack = document.createElement("div");
    stack.className = "toast-stack";
    // aria-live without role="status": status implies aria-atomic, which
    // would re-announce every toast already in the stack each time a new
    // one is appended.
    stack.setAttribute("aria-live", "polite");
    document.body.appendChild(stack);
    return stack;
  }

  function appendToastMessage(body, message, kind) {
    var messageWrap = document.createElement("span");
    messageWrap.className = "toast-message-wrap";

    var icon = document.createElement("span");
    icon.className = "toast-icon";
    icon.setAttribute("aria-hidden", "true");
    if (kind === "error") {
      icon.classList.add("toast-icon-error");
    }
    messageWrap.appendChild(icon);

    var text = document.createElement("span");
    text.className = "toast-message";
    text.textContent = message;
    messageWrap.appendChild(text);

    body.appendChild(messageWrap);
  }

  var successStatusClearTimers = new WeakMap();

  function initToastAPI() {
    // The live region must already be in the accessibility tree before the
    // first toast lands in it — a region inserted and populated in the same
    // breath is skipped by screen readers — so the stack is created eagerly
    // instead of on first use.
    var stack = createToastStack();

    function getStack() {
      return stack;
    }

    window.showToast = function (message, kind) {
      if (!message) {
        return;
      }

      var container = getStack();
      var toast = document.createElement("div");
      toast.className = (kind === "error" ? "status-error" : "status-ok") + " reveal";
      var body = document.createElement("div");
      body.className = "toast-body";
      appendToastMessage(body, message, kind === "error" ? "error" : "ok");

      var closeButton = document.createElement("button");
      closeButton.type = "button";
      closeButton.className = "toast-close";
      closeButton.setAttribute("aria-label", document.body.getAttribute("data-toast-close") || "Close");
      closeButton.addEventListener("click", function () {
        toast.remove();
      });
      body.appendChild(closeButton);

      toast.appendChild(body);
      container.appendChild(toast);

      window.setTimeout(function () {
        if (!toast.parentNode) {
          return;
        }
        toast.classList.add("toast-exit");
        window.setTimeout(function () {
          toast.remove();
        }, TOAST_EXIT_MS);
      }, TOAST_VISIBLE_MS);
    };
  }

  function getSaveFeedbackFormFromEvent(event) {
    var target = getEventTarget(event);
    if (!target || !target.closest) {
      return null;
    }
    return target.closest("form[data-save-feedback]");
  }

  function setSaveButtonState(form, isBusy) {
    if (!form) {
      return;
    }
    var button = form.querySelector("[data-save-button]");
    if (!button) {
      return;
    }

    // A focused button that becomes disabled drops focus to BODY, and being
    // enabled again does not give it back: note the hold going in, restore it
    // coming out, unless the owner moved on meanwhile.
    // Only the first busy call: a repeat on a button already disabled sees
    // BODY and would erase what the first one noted.
    if (isBusy && !button.disabled) {
      button.__ovumcyHeldFocus = document.activeElement === button;
    }
    button.disabled = isBusy;
    var savingLabel = button.getAttribute("data-saving-label");
    if (isBusy) {
      button.setAttribute("aria-busy", "true");
      button.classList.add("btn-loading");
      // Text-only buttons; the first busy call alone records what to restore.
      if (savingLabel && button.__ovumcyIdleLabel === undefined && !button.children.length) {
        button.__ovumcyIdleLabel = button.textContent;
        button.textContent = savingLabel;
      }
      return;
    }
    button.removeAttribute("aria-busy");
    button.classList.remove("btn-loading");
    if (button.__ovumcyIdleLabel !== undefined) {
      button.textContent = button.__ovumcyIdleLabel;
      button.__ovumcyIdleLabel = undefined;
    }
    if (button.__ovumcyHeldFocus) {
      button.__ovumcyHeldFocus = false;
      if (focusIsLost()) {
        restoreFocus(button);
      }
    }
  }

  function clearStatusTargetIfEmpty(target) {
    if (!target || target.querySelector(".status-ok") || target.querySelector(".status-error")) {
      return;
    }
    // A success status taken down after the account-changed notice replaced it
    // (its clear timer, a dismiss) leaves that notice standing.
    if (saveStatusHoldsAccountChange(target)) {
      return;
    }
    target.textContent = "";
  }

  function closeLabelText() {
    return document.body.getAttribute("data-toast-close") || "Close";
  }

  function ensureDismissibleSuccessStatus(target) {
    if (!target || !target.querySelector) {
      return null;
    }

    var successNode = target.querySelector(".status-ok");
    if (!successNode) {
      return null;
    }

    if (successNode.querySelector(".toast-close")) {
      return successNode;
    }

    var message = String(successNode.textContent || "").trim();
    successNode.textContent = "";

    var body = document.createElement("div");
    body.className = "toast-body";
    appendToastMessage(body, message, "ok");

    var closeButton = document.createElement("button");
    closeButton.type = "button";
    closeButton.className = "toast-close";
    closeButton.setAttribute("aria-label", closeLabelText());
    closeButton.setAttribute("data-dismiss-status", "true");
    body.appendChild(closeButton);

    successNode.appendChild(body);
    return successNode;
  }

  function scheduleClearSuccessStatus(target) {
    var successNode = ensureDismissibleSuccessStatus(target);
    if (!successNode) {
      return;
    }

    var existingTimer = successStatusClearTimers.get(successNode);
    if (existingTimer) {
      window.clearTimeout(existingTimer);
      successStatusClearTimers.delete(successNode);
    }

    // A status the server declares persistent carries safety guidance — the
    // prediction pause with its red-flag line — and stays until the owner
    // dismisses it. The server states the kind; nothing here reads the copy.
    if (successNode.getAttribute("data-status-kind") === "persistent") {
      return;
    }

    var timer = window.setTimeout(function () {
      if (!target.contains(successNode)) {
        successStatusClearTimers.delete(successNode);
        clearStatusTargetIfEmpty(target);
        return;
      }

      successNode.classList.add("toast-exit");
      window.setTimeout(function () {
        if (target.contains(successNode)) {
          successNode.remove();
        }
        successStatusClearTimers.delete(successNode);
        clearStatusTargetIfEmpty(target);
      }, TOAST_EXIT_MS);
    }, TOAST_VISIBLE_MS);
    successStatusClearTimers.set(successNode, timer);
  }

  // Take down the success status a region holds, with its pending clear: a later
  // save whose answer says nothing new must not leave an earlier answer standing.
  // A failure notice in the same region is not a success status and stays.
  function withdrawSuccessStatus(target) {
    var successNode = target && target.querySelector ? target.querySelector(".status-ok") : null;
    var timer;
    while (successNode) {
      timer = successStatusClearTimers.get(successNode);
      if (timer) {
        window.clearTimeout(timer);
        successStatusClearTimers.delete(successNode);
      }
      successNode.remove();
      successNode = target.querySelector(".status-ok");
    }
    clearStatusTargetIfEmpty(target);
  }

  // A success status that declares data-status-kind="clears-fields" says the
  // form it sits in is finished with: a credential form must not leave the
  // password the owner typed in the page after it was used. The fields are
  // emptied here and an input event follows each, so a strength checklist or a
  // mismatch hint bound to them reads the empty value too. Only the form that
  // owns the island is touched.
  function clearFieldsOfCompletedForm(island, successNode) {
    if (!island || !successNode || successNode.getAttribute("data-status-kind") !== "clears-fields") {
      return;
    }
    var form = island.closest ? island.closest("form") : null;
    if (!form || typeof form.reset !== "function") {
      return;
    }
    form.reset();
    // A form's own input handlers empty its status island (an edit makes the
    // last message stale), and these events are not an edit: the success
    // message is held out of the island while they run and put back after.
    var parent = successNode.parentNode;
    var next = successNode.nextSibling;
    if (parent) {
      parent.removeChild(successNode);
    }
    var fields = form.querySelectorAll("input[type=password], input[type=text]");
    for (var index = 0; index < fields.length; index++) {
      if (fields[index].closest(".sr-only")) {
        continue;
      }
      fields[index].dispatchEvent(new Event("input", { bubbles: true }));
    }
    if (parent) {
      parent.insertBefore(successNode, next && next.parentNode === parent ? next : null);
    }
  }

  function showResponseNotice(xhr) {
    var message;
    if (!xhr || typeof xhr.getResponseHeader !== "function" || typeof window.showToast !== "function") {
      return;
    }

    message = typeof window.__ovumcyDecodeResponseNoticeHeader === "function"
      ? window.__ovumcyDecodeResponseNoticeHeader(xhr.getResponseHeader("X-Ovumcy-Notice"))
      : String(xhr.getResponseHeader("X-Ovumcy-Notice") || "").trim();
    if (!message) {
      return;
    }
    window.showToast(message, "error");
  }

  // Parses a server error response into the message the client may show. The
  // fragment is parsed with DOMParser and only its TEXT is adopted: server
  // templates already escape user-supplied values, so today this is purely
  // defense-in-depth — any future regression that lets unescaped HTML into an
  // error response would otherwise become an instant DOM-XSS through
  // `target.innerHTML = responseText`.
  function parseServerStatusError(responseText) {
    if (!responseText || responseText.indexOf("status-error") === -1) {
      return null;
    }

    var doc = new DOMParser().parseFromString(responseText, "text/html");
    var fragment = doc.querySelector(".status-error");
    return {
      text: fragment ? fragment.textContent : responseText,
      key: fragment ? fragment.getAttribute("data-flash-key") || "" : ""
    };
  }

  // A day entry lives only in the form the owner typed it into: no draft is
  // written to storage, no offline cache, no service worker. That live form is
  // the whole recovery mechanism, so a save that does not land must leave every
  // field untouched and hand back a control that resubmits the same node.
  //
  // A self-hosted instance is regularly unreachable — the owner is off the home
  // network — so a failed save is a transport event, not a finding about the
  // owner's body. It is rendered on the neutral status-notice surface rather
  // than the red status-error one, inside the existing aria-live="polite"
  // container, and never as a success.
  //
  // Both day forms answer to it: the calendar editor, which saves on an
  // explicit press, and the dashboard journal, which saves itself. Two failure
  // surfaces for one kind of event would drift apart, so the selector below is
  // the single membership test — widened rather than duplicated.
  var DAY_SAVE_FORM_SELECTOR = "[data-day-editor-form], [data-dashboard-save-form]";

  function dayEditorFormFromEvent(event) {
    var form = getSaveFeedbackFormFromEvent(event);
    if (!form || !form.matches || !form.matches(DAY_SAVE_FORM_SELECTOR)) {
      return null;
    }
    return form;
  }

  // A notice that the account changed outranks every other status a day form's
  // region can be given until the next save of that form starts: an answer to a
  // request made before it (a save's own feedback, a failure, the conflict
  // choice's read) knows nothing of the change, and whichever lands last would
  // otherwise take the region, leaving a "try again" that cannot help or a
  // success beside a session that is no longer this page's.
  function isAccountChangedNoticeKey(messageKey) {
    return messageKey === ACCOUNT_CHANGED_NOTICE_KEY || messageKey === OPEN_ACCOUNT_CHANGED_NOTICE_KEY;
  }

  function saveStatusHoldsAccountChange(target) {
    var keys = target && target.querySelectorAll ? target.querySelectorAll("[data-notice-key]") : [];
    for (var index = 0; index < keys.length; index++) {
      if (isAccountChangedNoticeKey(keys[index].getAttribute("data-notice-key"))) {
        return true;
      }
    }
    return false;
  }

  // The next save of the form starts: what it answers is about the session as
  // it is now, so the account-changed notice stops holding the region. A
  // request of another control whose answer is written to the same region (the
  // cycle-start form beside a day form) starts the same way.
  function releaseAccountChangedRegion(target) {
    if (saveStatusHoldsAccountChange(target)) {
      target.replaceChildren();
    }
  }

  function releaseAccountChangedNotice(form) {
    releaseAccountChangedRegion(form && form.querySelector ? form.querySelector(".save-status") : null);
  }

  // Whether an answer to a request sent before the region took the
  // account-changed notice is kept out of it: every answer is, except that same
  // refusal. The htmx swap and the error rendering both ask here, so neither
  // route of a stale answer reaches the region.
  function accountChangeHoldRefuses(target, responseText) {
    if (!saveStatusHoldsAccountChange(target)) {
      return false;
    }
    var parsed = parseServerStatusError(String(responseText || ""));
    return !(parsed && isAccountChangedNoticeKey(parsed.key));
  }

  // A refused save is reported in the status region at the foot of the form,
  // which on a desktop viewport can sit below the fold while the chosen value
  // stays highlighted as if it had been saved. The notice is scrolled to the
  // nearest edge of the viewport (no jump when it is already on screen), so a
  // failure is at least as visible as the success toast.
  function revealDaySaveNotice(notice) {
    if (notice && typeof notice.scrollIntoView === "function") {
      notice.scrollIntoView({ block: "nearest" });
    }
  }

  function renderDaySaveFailure(form, message, origin, messageKey) {
    var target = form && form.querySelector ? form.querySelector(".save-status") : null;
    if (!target || !message) {
      return false;
    }
    if (!isAccountChangedNoticeKey(messageKey) && saveStatusHoldsAccountChange(target)) {
      // Rendered, as far as the caller is concerned: the region already says
      // why no save can land, and no fallback may write over it either.
      return true;
    }
    if (messageKey === CSRF_REFUSED_NOTICE_KEY) {
      // The transport's own copy tells the owner to reload, which discards the
      // entry. The token is re-read behind this notice instead
      // (refreshCSRFToken), so the Retry beside it is the way out.
      message = form.getAttribute("data-day-save-refused-text") || message;
    }

    var notice = document.createElement("div");
    notice.className = "status-notice";
    notice.setAttribute("data-day-save-failed", origin);

    var text = document.createElement("span");
    text.className = "status-notice-message";
    text.textContent = message;
    if (messageKey) {
      text.setAttribute("data-notice-key", messageKey);
    }
    notice.appendChild(text);

    if (messageKey === DAY_SAVE_CONFLICT_NOTICE_KEY) {
      // Another device changed a field this save changes too. A retry of the
      // same save would be refused again; the owner chooses whose value the
      // day keeps instead, and the entry stays in the form until then.
      notice.setAttribute("data-day-save-conflict", "true");
      notice.appendChild(daySaveConflictChoice(form, "mine", "data-day-conflict-keep-label", "Keep mine"));
      notice.appendChild(daySaveConflictChoice(form, "theirs", "data-day-conflict-take-label", "Take theirs"));
      target.replaceChildren(notice);
      revealDaySaveNotice(notice);
      return true;
    }

    if (isAccountChangedNoticeKey(messageKey)) {
      // The form was rendered for another account than the one now signed in:
      // no retry can land it, so the notice offers none, and no sign-in link
      // either. The entry stays in the form, untouched. The read-side key is the
      // dashboard's header refresh, refused for the same reason.
      target.replaceChildren(notice);
      revealDaySaveNotice(notice);
      return true;
    }

    var retry = document.createElement("button");
    // Explicitly type="button": the status container sits inside the form, and
    // a default submit button here would fire a second save on every click that
    // reaches it.
    retry.type = "button";
    retry.className = "status-notice-action";
    retry.setAttribute("data-day-save-retry", "true");
    retry.textContent = form.getAttribute("data-day-save-retry-label") || "Try again";

    if (messageKey === SESSION_EXPIRED_NOTICE_KEY) {
      notice.appendChild(daySaveSignInLink(form));
    }
    notice.appendChild(retry);

    target.replaceChildren(notice);
    revealDaySaveNotice(notice);
    return true;
  }

  // A save refused because the session is gone cannot be fixed by retrying in
  // place, and signing in again in THIS tab navigates away from the only copy
  // of the entry. So the refusal offers the sign-in page in a new tab: the entry
  // stays in this page's form, the new tab sets a fresh session cookie, and the
  // retry beside the link then resubmits the same form under it. The CSRF token
  // the retry sends is read from the page at send time and survives the
  // sign-in — the token cookie is not rotated by authentication — so the retry
  // is not refused for a stale token; if the token did go stale meanwhile,
  // refreshCSRFToken below replaces it.
  //
  // The link is a fixed same-origin path carrying nothing from the entry or the
  // account, and nothing from the entry is written anywhere to survive the trip.
  var SESSION_EXPIRED_NOTICE_KEY = "common.error.unauthorized";
  var SIGN_IN_PATH = "/login";

  // If the account signed in from the other tab is not the one this form was
  // rendered for, the server refuses the retry (409) rather than write this
  // entry into that account; the form carries an opaque binding to the account
  // that rendered it.
  var ACCOUNT_CHANGED_NOTICE_KEY = "daylog.save_account_changed";
  // The read-side counterpart: the calendar's fetch of a day from a page
  // rendered for another account is refused with its own copy, since nothing
  // was being saved, and so is the refresh of its grid, with another: the grid
  // on screen stays as it was rendered, and nothing is being opened.
  var OPEN_ACCOUNT_CHANGED_NOTICE_KEY = "daylog.open_account_changed";
  var GRID_ACCOUNT_CHANGED_NOTICE_KEY = "daylog.grid_account_changed";

  // The retry above reads the CSRF token from the page at send time, and the
  // sign-in happens in another tab. The token cookie is not rotated by signing
  // in, but it can be gone by then: the server forgets a token after an hour
  // without a request carrying it, and a restart forgets every one. The other
  // tab's first page load then mints a new token and cookie, and this tab's
  // <meta> keeps the old one for good — every retry and every later autosave
  // would be refused 403 until a reload, which discards the entry.
  //
  // So a write refused by the CSRF check re-reads the token from the page
  // the owner is already on: a plain same-origin GET of the current path, which the server
  // answers with the token its cookie holds. Only the <meta> content (and the
  // hidden token inputs that mirror it) is adopted, after a shape check, and
  // only from a same-origin response; nothing else from the response enters the
  // page. The write is never re-sent from here — the owner's Retry is the only
  // thing that sends it again — and a refresh that fails leaves the notice and
  // the entry exactly as they were.
  var CSRF_TOKEN_SHAPE = /^[A-Za-z0-9._~+/=-]{8,512}$/;
  var csrfRefreshPending = null;

  // The CSRF check answers a 403 under a key of its own; every other 403 the
  // app gives (owner access, onboarding, a required password change, the shared
  // forbidden) carries a different key, and a fresh token cannot help any of
  // them.
  var CSRF_REFUSED_NOTICE_KEY = "common.error.csrf_refused";

  // A 403 that names no key at all did not come from the app, whose every
  // refusal is keyed: it is a proxy's or a firewall's own page standing in front
  // of it. The token may be stale behind it all the same, and the server was
  // reached, so it is treated as the CSRF refusal — token refreshed, refusal
  // copy shown — rather than as an unreachable server. The copy comes from the
  // page (body data-csrf-refused), since no fragment carried it.
  function isCSRFRefusal(status, refusalKey) {
    return Number(status) === 403 && (!refusalKey || refusalKey === CSRF_REFUSED_NOTICE_KEY);
  }

  function csrfRefusalCopy() {
    return document.body.getAttribute("data-csrf-refused") || "That action was refused. Please try again; if it is refused again, reload the page.";
  }

  // What an error answer says, parsed once. A CSRF refusal that carried no key
  // is given the CSRF key and copy here, so every surface renders it as the
  // refusal it is.
  function readServerRefusal(status, responseText) {
    var error = parseServerStatusError(typeof responseText === "string" ? responseText : "");
    var csrf = isCSRFRefusal(status, error ? error.key : "");
    if (csrf && (!error || !error.key)) {
      error = { text: csrfRefusalCopy(), key: CSRF_REFUSED_NOTICE_KEY };
    }
    return { error: error, csrf: csrf };
  }

  function csrfTokenFromPage(text) {
    if (!text || typeof DOMParser !== "function") {
      return "";
    }
    var meta = new DOMParser().parseFromString(text, "text/html").querySelector('meta[name="csrf-token"]');
    var token = meta ? String(meta.getAttribute("content") || "").trim() : "";
    return CSRF_TOKEN_SHAPE.test(token) ? token : "";
  }

  // An answer that does not say where it came from is not taken as same-origin.
  function responseIsSameOrigin(response) {
    if (!response || !response.url) {
      return false;
    }
    try {
      return new URL(response.url, window.location.href).origin === window.location.origin;
    } catch {
      return false;
    }
  }

  function adoptCSRFToken(token) {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (!meta) {
      return false;
    }
    meta.setAttribute("content", token);
    document.querySelectorAll('input[type="hidden"][name="csrf_token"]').forEach(function (input) {
      input.value = token;
    });
    return true;
  }

  // The page the refresh reads the token from. It is NOT the current page: a
  // refusal can come from a control on a surface whose GET spends or mints a
  // one-time value (the TOTP enrolment page mints a new secret into its setup
  // cookie on every visit, so re-fetching it would invalidate the QR code the
  // owner is still scanning). /privacy is public, renders through the base
  // layout that carries the csrf-token meta, and sets no cookie but the CSRF
  // one. The Go test TestPrivacyPageIsASideEffectFreeCSRFTokenSource pins both
  // halves; change this URL only to another page that test also holds.
  var CSRF_REFRESH_PAGE_URL = "/privacy";

  // One refresh at a time: a second refused write while one is in flight shares
  // it. Resolves true only when the page's token was replaced.
  function refreshCSRFToken() {
    if (csrfRefreshPending) {
      return csrfRefreshPending;
    }
    if (typeof window.fetch !== "function") {
      return Promise.resolve(false);
    }

    var pending = Promise.resolve().then(function () {
      return window.fetch(CSRF_REFRESH_PAGE_URL, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers: { Accept: "text/html" }
      });
    }).then(function (response) {
      if (!response || !response.ok || !responseIsSameOrigin(response) || typeof response.text !== "function") {
        return "";
      }
      return response.text();
    }).then(function (text) {
      var token = csrfTokenFromPage(text);
      return token ? adoptCSRFToken(token) : false;
    }).catch(function () {
      return false;
    }).then(function (refreshed) {
      if (csrfRefreshPending === pending) {
        csrfRefreshPending = null;
      }
      return refreshed;
    });
    csrfRefreshPending = pending;
    return pending;
  }

  // Only the CSRF refusal refreshes: a 403 under any other key is not one a
  // fresh token can fix, and refreshing on it would fetch a whole page on every
  // such refusal. Every surface that shows the CSRF refusal tells the owner to
  // try again, so every one of them re-reads the token here, not only the day
  // writes. The notice is rendered before the refresh settles, so the owner is
  // never made to wait for it; a Retry pressed in the meantime waits for it
  // instead.
  function refreshAfterCSRFRefusal(refusal) {
    if (refusal && refusal.csrf) {
      refreshCSRFToken();
    }
  }

  function afterCSRFRefresh(action) {
    if (csrfRefreshPending) {
      csrfRefreshPending.then(action);
      return;
    }
    action();
  }

  // A day save refused (409) because a field it changes was changed on another
  // device since this page read it.
  var DAY_SAVE_CONFLICT_NOTICE_KEY = "daylog.save_conflict";

  function daySaveConflictChoice(form, choice, labelAttribute, fallback) {
    var button = document.createElement("button");
    // type="button" for the same reason as the retry: the notice sits inside
    // the form.
    button.type = "button";
    button.className = "status-notice-action";
    button.setAttribute("data-day-conflict-choice", choice);
    button.textContent = form.getAttribute(labelAttribute) || fallback;
    return button;
  }

  function daySaveSignInLink(form) {
    var link = document.createElement("a");
    link.className = "status-notice-action";
    link.href = SIGN_IN_PATH;
    link.target = "_blank";
    link.rel = "noopener";
    link.setAttribute("data-day-save-sign-in", "true");
    link.textContent = form.getAttribute("data-day-save-sign-in-label") || "Sign in in a new tab";
    return link;
  }

  // The calendar page renders an empty live region of its own, outside every
  // swap. A refusal's text is written into it: text changing inside a region
  // that already exists is announced, a node arriving with role="status" is not.
  //
  // The region is emptied at once and filled after a delay. Emptied and
  // refilled in the same task, the region ends the task holding the text it
  // already held, so a refusal repeating the previous one is not a change a
  // screen reader sees and is not announced. The delay is not 0: a 0 ms task can
  // still run before the next rendering and accessibility-tree update, which
  // would see empty-then-same-text as no change. It outlasts one frame
  // (about 16 ms at 60 Hz) with room to spare. A second refusal before the fill
  // replaces the pending one: only the latest text is written.
  var CALENDAR_REFUSAL_FILL_DELAY_MS = 150;
  var calendarRefusalFill = null;

  function announceCalendarRefusal(message) {
    var region = document.querySelector("[data-calendar-refusal-announcer]");
    if (!region || !message) {
      return;
    }
    if (calendarRefusalFill !== null) {
      window.clearTimeout(calendarRefusalFill);
    }
    region.textContent = "";
    calendarRefusalFill = window.setTimeout(function () {
      calendarRefusalFill = null;
      region.textContent = message;
    }, CALENDAR_REFUSAL_FILL_DELAY_MS);
  }

  // The calendar fetches its day editor, and every request from the page names
  // the account the page was rendered for. When another account has signed in
  // since, the server refuses the fetch (or a control inside the editor) with
  // the same account-changed key a refused save carries. htmx swaps no error
  // response, so without this the editor area would stay blank, or keep the
  // skeleton, with no word on why. Only the message TEXT is adopted. An editor
  // already open stays: a refused control or day switch must not take the
  // entry typed into it, so the notice leads the editor; only a skeleton or a
  // blank area gives way to the notice.
  //
  // The grid refresh after a save is refused the same way. The grid it would
  // have replaced stays on screen as rendered, so the notice leads it rather
  // than replacing it, and is announced: nothing the owner is looking at
  // changed. A notice inserted as a new node is not announced by a screen
  // reader, so the text is also written into the page's own live region, which
  // exists before it changes.
  //
  // refusal is the parsed answer (parseServerStatusError), read once by the
  // caller.
  function renderCalendarAccountRefusal(target, refusal) {
    if (!target || (target.id !== "day-editor" && target.id !== "calendar-grid-panel")) {
      return false;
    }
    if (
      !refusal ||
      (refusal.key !== OPEN_ACCOUNT_CHANGED_NOTICE_KEY &&
        refusal.key !== GRID_ACCOUNT_CHANGED_NOTICE_KEY &&
        refusal.key !== ACCOUNT_CHANGED_NOTICE_KEY)
    ) {
      return false;
    }

    var notice = document.createElement("div");
    notice.className = "status-notice";
    var text = document.createElement("span");
    text.className = "status-notice-message";
    text.setAttribute("data-notice-key", refusal.key);
    text.textContent = String(refusal.text || "").trim();
    notice.appendChild(text);
    announceCalendarRefusal(text.textContent);

    if (target.id === "day-editor") {
      notice.setAttribute("data-day-editor-refused", "account-changed");
      var previousNotice = target.querySelector("[data-day-editor-refused]");
      if (previousNotice) {
        previousNotice.remove();
      }
      if (target.querySelector("[data-day-editor-form]")) {
        target.prepend(notice);
        // The refused controls sit at the editor's foot; on a long editor the
        // notice above it would land out of view.
        if (typeof notice.scrollIntoView === "function") {
          notice.scrollIntoView({ block: "nearest" });
        }
      } else {
        target.replaceChildren(notice);
      }
      return true;
    }

    notice.setAttribute("data-calendar-grid-refused", "account-changed");
    var previous = target.querySelector("[data-calendar-grid-refused]");
    if (previous) {
      previous.remove();
    }
    target.prepend(notice);
    return true;
  }

  function renderDaySaveUnreachable(form) {
    return renderDaySaveFailure(
      form,
      form.getAttribute("data-day-save-failed-text") || "Couldn't save. Your entry is still here.",
      "unreachable",
      ""
    );
  }

  // A failed htmx day save older than the save the form's base already holds is
  // not shown: the newer save carried everything typed up to it (the dashboard
  // runner keeps the sequence; see __ovumcyHtmxDaySaveRefusalIgnored).
  function daySaveRefusalIgnored(form, responseText) {
    return typeof window.__ovumcyHtmxDaySaveRefusalIgnored === "function" &&
      window.__ovumcyHtmxDaySaveRefusalIgnored(form, responseText);
  }

  function handleDaySaveTransportFailure(event) {
    var form = dayEditorFormFromEvent(event);
    if (!form) {
      return;
    }
    if (!daySaveRefusalIgnored(form, "")) {
      renderDaySaveUnreachable(form);
    }
    // htmx fires afterRequest before sendError, so the button is already back;
    // re-assert it anyway, because a save button left disabled would take the
    // retry with it.
    setSaveButtonState(form, false);
  }

  // An htmx request that never got an answer (offline, aborted, timed out)
  // fires no responseError, so without this the status island kept whatever the
  // previous save said — a stale "Saved" beside a save that did not happen.
  // Every htmx request resolves its island the same way the answered paths
  // do; one whose target resolves to no island has nowhere to say it and is
  // left alone. The day editor and dashboard save are handled before this.
  function handleSettingsTransportFailure(event) {
    var detail = event ? event.detail : null;
    var form = getSaveFeedbackFormFromEvent(event);
    var target = detail ? detail.target : null;
    if (!target && form && form.getAttribute) {
      var selector = form.getAttribute("hx-target");
      try {
        target = selector ? document.querySelector(selector) : null;
      } catch {
        target = null;
      }
    }
    var island = statusContainerFor(target || form || getEventTarget(event), requestSourceFromEvent(event));
    if (!island) {
      return;
    }
    var fallback = document.body.getAttribute("data-request-failed") || "Request failed. Please try again.";
    renderErrorStatus(island, fallback);
    setSaveButtonState(form, false);
  }

  function handleHtmxTransportFailure(event) {
    if (dayEditorFormFromEvent(event)) {
      handleDaySaveTransportFailure(event);
      return;
    }
    handleSettingsTransportFailure(event);
  }

  function retryDaySave(form) {
    // A retry pressed while the token refresh after a 403 is still in flight
    // waits for it, so the resubmit carries the fresh token.
    afterCSRFRefresh(function () {
      resubmitDaySave(form);
    });
  }

  function resubmitDaySave(form) {
    // Resubmit the very same form node. Nothing was copied anywhere, so the
    // retry carries exactly what is on screen.
    //
    // The dashboard journal has no submit button to fall back on: its saves go
    // through the autosave runner, so the retry re-enters that runner instead
    // of asking htmx for a second mechanism on the same form.
    if (form.matches && form.matches("[data-dashboard-save-form]") && typeof window.__ovumcyRetryDashboardAutosave === "function") {
      window.__ovumcyRetryDashboardAutosave(form);
      return;
    }

    if (typeof form.requestSubmit === "function") {
      form.requestSubmit();
      return;
    }

    var saveButton = form.querySelector("[data-save-button]");
    if (saveButton) {
      saveButton.click();
    }
  }

  function initHTMXHooks() {
    // The server compares this with the language the request resolves to and
    // answers HX-Refresh when another tab has switched it, so a fragment never
    // lands in a different language than the page around it.
    document.body.addEventListener("htmx:configRequest", function (event) {
      var pageLanguage = currentPageLanguage();
      if (!pageLanguage || !event || !event.detail) {
        return;
      }
      event.detail.headers = event.detail.headers || {};
      event.detail.headers[PAGE_LANGUAGE_HEADER_NAME] = pageLanguage;
    });

    // htmx reloads on HX-Refresh before htmx:afterRequest clears a day save's
    // in-flight note, so the leave prompt would otherwise ask about a save
    // whose answer has already arrived.
    document.body.addEventListener("htmx:beforeOnLoad", function (event) {
      var xhr = event && event.detail ? event.detail.xhr : null;
      if (xhr && typeof xhr.getResponseHeader === "function" && xhr.getResponseHeader("HX-Refresh") === "true") {
        responseReloadStarted = true;
        rememberFocusAfterReload(event.detail.elt);
      }
    });

    document.body.addEventListener("htmx:configRequest", function (event) {
      var tokenMeta = document.querySelector('meta[name="csrf-token"]');
      if (!tokenMeta || !event || !event.detail) {
        return;
      }

      var token = tokenMeta.getAttribute("content");
      if (!token) {
        return;
      }

      // The form parameter is only attached to non-GET requests: htmx puts
      // parameters into the URL query for GET (methodsThatUseUrlParams), and
      // the token must never appear in URLs — browser history and reverse-
      // proxy access logs keep them. GETs are not CSRF-checked; the header
      // still rides along on every request.
      var verb = String(event.detail.verb || "").toLowerCase();
      if (verb !== "get") {
        event.detail.parameters = event.detail.parameters || {};
        event.detail.parameters.csrf_token = token;
      }
      event.detail.headers = event.detail.headers || {};
      event.detail.headers["X-CSRF-Token"] = token;

      var timezone = currentClientTimezone();
      if (timezone) {
        event.detail.headers[TIMEZONE_HEADER_NAME] = timezone;
      }
    });

    // A form the browser refuses to submit sends no request, so nothing else
    // replaces its status row: the previous save's "Saved." would sit beside the
    // native validation bubble. `invalid` does not bubble, hence the capture.
    document.addEventListener("invalid", function (event) {
      var form = event.target && event.target.form;
      if (!form || !form.matches || !form.matches("form[data-save-feedback]")) {
        return;
      }
      var selector = form.getAttribute("hx-target");
      var target = (selector ? document.querySelector(selector) : null) || form.querySelector(".save-status");
      withdrawSuccessStatus(statusContainerFor(target, event.target));
    }, true);

    document.body.addEventListener("htmx:beforeRequest", function (event) {
      var statusTarget = statusContainerFor(event && event.detail ? event.detail.target : null, requestSourceFromEvent(event));
      // A day save sent through htmx (the calendar's Save and its retry) is the
      // start the dashboard runner marks by clearing its notice.
      releaseAccountChangedNotice(dayEditorFormFromEvent(event));
      releaseAccountChangedRegion(statusTarget);
      setSaveButtonState(getSaveFeedbackFormFromEvent(event), true);
    });

    // htmx writes a successful answer into its target itself, past every
    // renderer above: an answer to a request sent before the account-changed
    // notice (the calendar's Save that landed before the switch) would replace
    // the notice whenever it arrives last.
    document.body.addEventListener("htmx:beforeSwap", function (event) {
      var detail = event ? event.detail : null;
      if (!detail || !detail.shouldSwap) {
        return;
      }
      if (accountChangeHoldRefuses(statusContainerFor(detail.target, requestSourceFromEvent(event)), detail.xhr ? detail.xhr.responseText : "")) {
        detail.shouldSwap = false;
      }
    });

    document.body.addEventListener("htmx:afterRequest", function (event) {
      var form = getSaveFeedbackFormFromEvent(event);
      var xhr = event && event.detail ? event.detail.xhr : null;
      var ignored = !(event && event.detail && event.detail.successful) && form &&
        daySaveRefusalIgnored(form, xhr ? xhr.responseText : "");
      setSaveButtonState(form, false);
      showResponseNotice(xhr);
      if (form && xhr && event.detail.successful && typeof window.__ovumcyApplyPeriodOffConfirmHeader === "function") {
        window.__ovumcyApplyPeriodOffConfirmHeader(form, xhr.getResponseHeader("X-Ovumcy-Period-Off-Confirm"), xhr.getResponseHeader("X-Ovumcy-Period-Off-Confirm-Key"));
      }
      // A stale refusal leaves the indicator to the newer save that answered.
      if (!ignored && form && form.matches && form.matches("[data-dashboard-save-form]") && typeof window.__ovumcyFinalizeDashboardManualSave === "function") {
        window.__ovumcyFinalizeDashboardManualSave(form);
      }
    });

    document.body.addEventListener("htmx:afterSwap", function (event) {
      var target = statusContainerFor(event && event.detail ? event.detail.target : null, requestSourceFromEvent(event));
      if (!target) {
        return;
      }

      var successNode = target.querySelector(".status-ok");
      if (!successNode) {
        return;
      }

      clearFieldsOfCompletedForm(target, successNode);
      scheduleClearSuccessStatus(target);
    });

    document.body.addEventListener("htmx:afterSettle", function (event) {
      var target = statusContainerFor(event && event.detail ? event.detail.target : null, requestSourceFromEvent(event));
      if (!target) {
        return;
      }
      scheduleClearSuccessStatus(target);
    });

    document.body.addEventListener("click", function (event) {
      var dismissButton = closestFromEvent(event, "button[data-dismiss-status]");
      if (!dismissButton) {
        return;
      }

      var statusNode = dismissButton.closest(".status-ok, .status-error");
      if (!statusNode) {
        return;
      }

      var parent = statusNode.parentElement;
      statusNode.remove();
      clearStatusTargetIfEmpty(parent);
    });

    document.body.addEventListener("htmx:sendError", handleHtmxTransportFailure);
    document.body.addEventListener("htmx:sendAbort", handleHtmxTransportFailure);
    document.body.addEventListener("htmx:timeout", handleHtmxTransportFailure);

    document.body.addEventListener("click", function (event) {
      var retryButton = closestFromEvent(event, "[data-day-save-retry]");
      if (!retryButton) {
        return;
      }

      var form = retryButton.closest("form[data-day-editor-form], form[data-dashboard-save-form]");
      if (!form) {
        return;
      }

      event.preventDefault();
      retryDaySave(form);
    });

    document.body.addEventListener("click", function (event) {
      var choiceButton = closestFromEvent(event, "[data-day-conflict-choice]");
      var form = choiceButton ? choiceButton.closest("form[data-day-editor-form], form[data-dashboard-save-form]") : null;
      if (!form || typeof window.__ovumcyResolveDaySaveConflict !== "function") {
        return;
      }
      event.preventDefault();
      window.__ovumcyResolveDaySaveConflict(form, choiceButton.getAttribute("data-day-conflict-choice"));
    });

    document.body.addEventListener("htmx:responseError", function (event) {
      var target = event && event.detail ? event.detail.target : null;
      var form = getSaveFeedbackFormFromEvent(event);
      var dayForm = dayEditorFormFromEvent(event);

      // The body is read once; every branch below reuses this result.
      var xhr = event && event.detail ? event.detail.xhr : null;
      var refusal = readServerRefusal(xhr ? xhr.status : 0, xhr ? xhr.responseText : "");
      var serverError = refusal.error;
      refreshAfterCSRFRefusal(refusal);

      if (!dayForm && renderCalendarAccountRefusal(target, serverError)) {
        return;
      }

      if (dayForm && daySaveRefusalIgnored(dayForm, xhr ? xhr.responseText : "")) {
        return;
      }
      if (dayForm) {
        // The server answered, but not with a save. Keep its own message when
        // it sent one — it is more specific than any generic copy — and fall
        // back to the neutral "could not save" line otherwise. Either way the
        // owner gets the retry, and the typed entry is left alone.
        var serverMessage = serverError ? String(serverError.text || "").trim() : "";
        var rendered = serverMessage
          ? renderDaySaveFailure(dayForm, serverMessage, "rejected", serverError.key)
          : renderDaySaveUnreachable(dayForm);
        if (rendered) {
          return;
        }
      }
      target = statusContainerFor(target, requestSourceFromEvent(event));
      if (!target) {
        // A control with no status area of its own (the calendar editor's delete
        // and cycle-start controls, whose target is the editor itself) would
        // otherwise leave a refused write without a word.
        if (refusal.csrf && serverError && typeof window.showToast === "function") {
          window.showToast(String(serverError.text || "").trim(), "error");
        }
        if (form && form.matches && form.matches("[data-dashboard-save-form]") && typeof window.__ovumcyFinalizeDashboardManualSave === "function") {
          window.__ovumcyFinalizeDashboardManualSave(form);
        }
        return;
      }

      if (accountChangeHoldRefuses(target, xhr ? xhr.responseText : "")) {
        // A refusal of a control beside the day form (the cycle-start form)
        // sent before the notice: the region keeps the notice.
        return;
      }

      if (serverError) {
        // Safe-by-construction swap: only the parsed fragment's text is
        // adopted (see parseServerStatusError).
        var safeContainer = document.createElement("div");
        safeContainer.className = "status-error";
        safeContainer.textContent = serverError.text;
        target.replaceChildren(safeContainer);
        return;
      }

      var fallback = document.body.getAttribute("data-request-failed") || "Request failed. Please try again.";
      renderErrorStatus(target, fallback);
      if (form && form.matches && form.matches("[data-dashboard-save-form]") && typeof window.__ovumcyFinalizeDashboardManualSave === "function") {
        window.__ovumcyFinalizeDashboardManualSave(form);
      }
    });
  }

  function copyTextWithExecCommand(text) {
    return new Promise(function (resolve, reject) {
      var textarea = document.createElement("textarea");
      textarea.value = text;
      textarea.setAttribute("readonly", "readonly");
      textarea.className = "clipboard-helper";
      textarea.setAttribute("aria-hidden", "true");
      textarea.tabIndex = -1;
      document.body.appendChild(textarea);
      textarea.select();

      try {
        var copied = document.execCommand("copy");
        document.body.removeChild(textarea);
        if (copied) {
          resolve();
          return;
        }
      } catch {
        document.body.removeChild(textarea);
      }

      reject(new Error("copy_failed"));
    });
  }

  function writeTextToClipboard(text) {
    if (navigator.clipboard && typeof navigator.clipboard.writeText === "function") {
      return navigator.clipboard.writeText(text).catch(function () {
        return copyTextWithExecCommand(text);
      });
    }

    return copyTextWithExecCommand(text);
  }

  function setNodeHidden(node, hidden) {
    if (!node) {
      return;
    }
    if (hidden) {
      node.setAttribute("hidden", "");
      return;
    }
    node.removeAttribute("hidden");
  }

  function focusIsLost() {
    var active = document.activeElement;
    return !active || active === document.body || !active.isConnected;
  }

  // The one way an in-page action hands keyboard focus back: to the control it
  // was pressed on when that survives, else to a stable target (a heading, the
  // section a link points at). Disabling, hiding or replacing the focused
  // control drops focus to BODY, so every such action ends here. A target that
  // is not focusable by nature is made focusable by script only (tabindex -1,
  // never a tab stop).
  function restoreFocus(node, preventScroll) {
    if (!node || !node.isConnected || typeof node.focus !== "function") {
      return false;
    }
    if (!node.hasAttribute("tabindex") && !node.matches("a[href], button, input, select, textarea, summary")) {
      node.setAttribute("tabindex", "-1");
    }
    node.focus({ preventScroll: preventScroll !== false });
    return document.activeElement === node;
  }

  // A reload throws the page, and the focus with it. The control that asks for
  // one names, in data-focus-after-reload, what the reloaded page should focus;
  // the name outlives the reload in sessionStorage and is spent once.
  var FOCUS_AFTER_RELOAD_KEY = "ovumcy:focus-after-reload";
  var FOCUS_AFTER_RELOAD_TTL_MS = 15000;

  function rememberFocusAfterReload(source) {
    var holder = source && source.closest ? source.closest("[data-focus-after-reload]") : null;
    var selector = holder ? String(holder.getAttribute("data-focus-after-reload") || "") : "";
    if (!selector) {
      return;
    }
    try {
      window.sessionStorage.setItem(FOCUS_AFTER_RELOAD_KEY, Date.now() + "|" + selector);
    } catch {
      // Storage refused: the reload lands without a focus target, as before.
    }
  }

  function consumeFocusAfterReload() {
    var stored;
    try {
      stored = String(window.sessionStorage.getItem(FOCUS_AFTER_RELOAD_KEY) || "");
      window.sessionStorage.removeItem(FOCUS_AFTER_RELOAD_KEY);
    } catch {
      return;
    }
    // Written as "<ms>|<selector>": a name left by a reload that never came
    // (a blocked unload, a navigation elsewhere) must not fire on a later page.
    var split = stored.indexOf("|");
    var selector = split > 0 ? stored.slice(split + 1) : "";
    if (!selector || Date.now() - Number(stored.slice(0, split)) > FOCUS_AFTER_RELOAD_TTL_MS) {
      return;
    }
    // The target may arrive with a fragment the page loads on its own (the
    // calendar's day editor), so the first few swaps get another try.
    var deadline = Date.now() + 5000;
    function attempt() {
      if (!focusIsLost()) {
        return true;
      }
      try {
        return restoreFocus(document.querySelector(selector), false);
      } catch {
        return true;
      }
    }
    if (attempt()) {
      return;
    }
    function retry() {
      if (Date.now() > deadline || attempt()) {
        document.body.removeEventListener("htmx:afterSettle", retry);
      }
    }
    document.body.addEventListener("htmx:afterSettle", retry);
  }

  function parseDateValue(value) {
    var normalized = String(value || "").trim();
    if (!normalized) {
      return null;
    }

    var match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(normalized);
    if (!match) {
      return null;
    }

    var year = Number(match[1]);
    var month = Number(match[2]) - 1;
    var day = Number(match[3]);
    var parsed = new Date(year, month, day);
    if (
      isNaN(parsed.getTime()) ||
      parsed.getFullYear() !== year ||
      parsed.getMonth() !== month ||
      parsed.getDate() !== day
    ) {
      return null;
    }
    return parsed;
  }

  function formatDateValue(value) {
    var year = value.getFullYear();
    var month = String(value.getMonth() + 1).padStart(2, "0");
    var day = String(value.getDate()).padStart(2, "0");
    return year + "-" + month + "-" + day;
  }

  function decodeResponseNoticeHeader(raw) {
    var value = String(raw || "").trim();
    if (!value) {
      return "";
    }

    try {
      return decodeURIComponent(value.replace(/\+/g, "%20")).trim();
    } catch {
      return value;
    }
  }

  function sanitizeDateFieldDigits(raw, maxDigits) {
    return String(raw || "").replace(/\D/g, "").slice(0, maxDigits);
  }

  function padDateFieldSegment(raw, targetLength) {
    var sanitized = String(raw || "").trim();
    if (!sanitized) {
      return "";
    }
    return sanitized.length >= targetLength ? sanitized : sanitized.padStart(targetLength, "0");
  }

  function findDateFieldRoot(target) {
    if (!target) {
      return null;
    }
    if (target.matches && target.matches("[data-date-field]")) {
      return target;
    }
    return target.closest ? target.closest("[data-date-field]") : null;
  }

  function createLocalizedDateFieldController(root) {
    if (!root || !root.querySelector) {
      return null;
    }
    if (root.__ovumcyDateFieldController) {
      return root.__ovumcyDateFieldController;
    }

    var transportInput = root.querySelector("[data-date-field-value]");
    var dayInput = root.querySelector('[data-date-field-part="day"]');
    var monthInput = root.querySelector('[data-date-field-part="month"]');
    var yearInput = root.querySelector('[data-date-field-part="year"]');
    var openButton = root.querySelector("[data-date-field-open]");
    if (!transportInput || !dayInput || !monthInput || !yearInput) {
      return null;
    }

    var required = transportInput.getAttribute("data-date-field-required") === "true";
    var invalidMessage = String(root.getAttribute("data-date-field-invalid-message") || "Use a valid date.");
    var requiredMessage = String(root.getAttribute("data-date-field-required-message") || "Please enter a date.");
    var outOfRangeMessage = String(root.getAttribute("data-date-field-out-of-range-message") || "Choose a date in the allowed range.");
    var minDate = parseDateValue(transportInput.getAttribute("min") || "");
    var maxDate = parseDateValue(transportInput.getAttribute("max") || "");
    var currentValidationMessage = "";
    var syncingTransport = false;
    var syncingSegments = false;

    function setFieldValidation(message) {
      currentValidationMessage = String(message || "");
      dayInput.setCustomValidity(currentValidationMessage);
      monthInput.setCustomValidity(currentValidationMessage);
      yearInput.setCustomValidity(currentValidationMessage);
    }

    function readSegmentState() {
      var day = sanitizeDateFieldDigits(dayInput.value, 2);
      var month = sanitizeDateFieldDigits(monthInput.value, 2);
      var year = sanitizeDateFieldDigits(yearInput.value, 4);

      if (!day && !month && !year) {
        return {
          empty: true,
          valid: true,
          value: "",
          date: null
        };
      }

      if (day.length !== 2 || month.length !== 2 || year.length !== 4) {
        return {
          empty: false,
          valid: false,
          reason: "incomplete",
          value: ""
        };
      }

      var isoValue = year + "-" + month + "-" + day;
      var parsed = parseDateValue(isoValue);
      if (!parsed) {
        return {
          empty: false,
          valid: false,
          reason: "invalid",
          value: ""
        };
      }

      if ((minDate && parsed < minDate) || (maxDate && parsed > maxDate)) {
        return {
          empty: false,
          valid: false,
          reason: "out_of_range",
          value: isoValue,
          date: parsed
        };
      }

      return {
        empty: false,
        valid: true,
        value: isoValue,
        date: parsed
      };
    }

    function commitTransportValue(value, notify) {
      var nextValue = String(value || "");
      var changed = transportInput.value !== nextValue;
      transportInput.value = nextValue;
      if (notify && changed) {
        transportInput.dispatchEvent(new Event("input", { bubbles: true }));
        transportInput.dispatchEvent(new Event("change", { bubbles: true }));
      }
    }

    function syncSegmentsFromTransport() {
      if (syncingSegments) {
        return;
      }
      syncingTransport = true;
      var parsed = parseDateValue(transportInput.value);
      if (!parsed) {
        dayInput.value = "";
        monthInput.value = "";
        yearInput.value = "";
      } else {
        dayInput.value = String(parsed.getDate()).padStart(2, "0");
        monthInput.value = String(parsed.getMonth() + 1).padStart(2, "0");
        yearInput.value = String(parsed.getFullYear());
      }
      syncingTransport = false;
    }

    function syncTransportFromSegments(notify) {
      if (syncingTransport) {
        return;
      }

      syncingSegments = true;
      var state = readSegmentState();
      if (state.valid || state.reason === "out_of_range") {
        commitTransportValue(state.value, notify);
      } else {
        commitTransportValue("", notify);
      }
      syncingSegments = false;
    }

    function clearValidation() {
      setFieldValidation("");
    }

    function validate(options) {
      var state = readSegmentState();
      var resolvedInvalidMessage = options && options.invalidMessage ? String(options.invalidMessage) : invalidMessage;
      var resolvedRequiredMessage = options && options.requiredMessage ? String(options.requiredMessage) : requiredMessage;
      var resolvedOutOfRangeMessage = options && options.outOfRangeMessage ? String(options.outOfRangeMessage) : outOfRangeMessage;

      if (state.empty) {
        commitTransportValue("", false);
        if (required) {
          setFieldValidation(resolvedRequiredMessage);
          return false;
        }
        clearValidation();
        return true;
      }

      if (!state.valid) {
        if (state.reason === "out_of_range") {
          commitTransportValue(state.value, false);
          setFieldValidation(resolvedOutOfRangeMessage);
          return false;
        }

        commitTransportValue("", false);
        setFieldValidation(resolvedInvalidMessage);
        return false;
      }

      commitTransportValue(state.value, false);
      clearValidation();
      return true;
    }

    function focusFirstEditable() {
      var day = sanitizeDateFieldDigits(dayInput.value, 2);
      var month = sanitizeDateFieldDigits(monthInput.value, 2);
      var year = sanitizeDateFieldDigits(yearInput.value, 4);

      if (day.length < 2) {
        dayInput.focus();
        return dayInput;
      }
      if (month.length < 2) {
        monthInput.focus();
        return monthInput;
      }
      if (year.length < 4) {
        yearInput.focus();
        return yearInput;
      }
      dayInput.focus();
      return dayInput;
    }

    function reportValidity() {
      var target = focusFirstEditable();
      return target && typeof target.reportValidity === "function" ? target.reportValidity() : false;
    }

    function setSegmentValue(input, rawValue, maxDigits) {
      var nextValue = sanitizeDateFieldDigits(rawValue, maxDigits);
      if (input.value !== nextValue) {
        input.value = nextValue;
      }
    }

    function maybeAdvanceFocus(input, maxDigits, nextInput) {
      if (!nextInput) {
        return;
      }
      if (sanitizeDateFieldDigits(input.value, maxDigits).length === maxDigits && document.activeElement === input) {
        nextInput.focus();
        nextInput.select();
      }
    }

    function handleSegmentInput(input, maxDigits, nextInput) {
      return function () {
        setSegmentValue(input, input.value, maxDigits);
        clearValidation();
        syncTransportFromSegments(true);
        maybeAdvanceFocus(input, maxDigits, nextInput);
      };
    }

    function handleSegmentBlur(input, maxDigits) {
      return function () {
        var nextValue = sanitizeDateFieldDigits(input.value, maxDigits);
        if (maxDigits === 2 && nextValue.length === 1) {
          nextValue = padDateFieldSegment(nextValue, 2);
        }
        if (input.value !== nextValue) {
          input.value = nextValue;
        }
        syncTransportFromSegments(true);
      };
    }

    dayInput.addEventListener("input", handleSegmentInput(dayInput, 2, monthInput));
    monthInput.addEventListener("input", handleSegmentInput(monthInput, 2, yearInput));
    yearInput.addEventListener("input", handleSegmentInput(yearInput, 4, null));

    dayInput.addEventListener("blur", handleSegmentBlur(dayInput, 2));
    monthInput.addEventListener("blur", handleSegmentBlur(monthInput, 2));
    yearInput.addEventListener("blur", handleSegmentBlur(yearInput, 4));

    transportInput.addEventListener("input", function () {
      if (!syncingSegments) {
        clearValidation();
        syncSegmentsFromTransport();
      }
    });
    transportInput.addEventListener("change", function () {
      if (!syncingSegments) {
        clearValidation();
        syncSegmentsFromTransport();
      }
    });

    syncSegmentsFromTransport();
    clearValidation();

    root.__ovumcyDateFieldController = {
      root: root,
      input: transportInput,
      dayInput: dayInput,
      monthInput: monthInput,
      yearInput: yearInput,
      openButton: openButton,
      isCustom: true,
      getValue: function () {
        return String(transportInput.value || "");
      },
      setValue: function (value) {
        commitTransportValue(value, false);
        syncSegmentsFromTransport();
        clearValidation();
      },
      clear: function () {
        commitTransportValue("", false);
        syncSegmentsFromTransport();
        clearValidation();
      },
      readState: readSegmentState,
      validate: validate,
      validationMessage: function () {
        return currentValidationMessage;
      },
      setCustomValidity: setFieldValidation,
      reportValidity: reportValidity,
      focus: function () {
        focusFirstEditable();
      },
      setDisabled: function (disabled) {
        var nextDisabled = !!disabled;
        transportInput.disabled = nextDisabled;
        dayInput.disabled = nextDisabled;
        monthInput.disabled = nextDisabled;
        yearInput.disabled = nextDisabled;
        if (openButton) {
          openButton.disabled = nextDisabled;
          openButton.setAttribute("aria-disabled", nextDisabled ? "true" : "false");
        }
      }
    };

    return root.__ovumcyDateFieldController;
  }

  window.__ovumcyDecodeResponseNoticeHeader = decodeResponseNoticeHeader;

  function bindLocalizedDateFields(scope) {
    var root = scope && scope.querySelectorAll ? scope : document;
    var fields = root.querySelectorAll("[data-date-field]");
    for (var index = 0; index < fields.length; index++) {
      createLocalizedDateFieldController(fields[index]);
    }
  }

  function getLocalizedDateFieldController(target) {
    var root = findDateFieldRoot(target);
    if (!root) {
      return null;
    }
    return createLocalizedDateFieldController(root);
  }

  window.__ovumcyBindLocalizedDateFields = bindLocalizedDateFields;
  window.__ovumcyGetDateFieldController = getLocalizedDateFieldController;

  // Counts in the unit the field's `maxlength` enforces: UTF-16 code units, so
  // an emoji outside the Basic Multilingual Plane counts as two. Counting code
  // points instead let the counter read half full on a field the browser had
  // already stopped accepting.
  function fieldCharacterLength(value) {
    return String(value || "").length;
  }

  function getRecoveryCodeText(refs) {
    var node = refs && refs.code ? refs.code : null;
    return node ? String(node.textContent || "").trim() : "";
  }

  // A day-count slider's aria-valuetext ("28 days", «28 дней»): the visible
  // readout is abbreviated, which a screen reader would read as a letter. The
  // server renders the catalogue's patterns per CLDR plural category on the
  // nearest data-day-count-* holder; Intl.PluralRules picks this value's one.
  function syncDayCountValueText(input) {
    var source = input && input.closest ? input.closest("[data-day-count-other]") : null;
    var value = parseInt(input ? input.value : "", 10);
    if (!source || !isFinite(value)) {
      return;
    }
    var category;
    try {
      category = new Intl.PluralRules(document.documentElement.lang || "en").select(value);
    } catch {
      category = "other";
    }
    var pattern = source.getAttribute("data-day-count-" + category) || source.getAttribute("data-day-count-other");
    input.setAttribute("aria-valuetext", pattern.replace("%d", String(value)));
  }

  function clampInteger(value, fallback, minValue, maxValue) {
    var numeric = Number(value);
    if (!isFinite(numeric)) {
      numeric = fallback;
    }
    numeric = Math.round(numeric);
    if (isFinite(minValue)) {
      numeric = Math.max(minValue, numeric);
    }
    if (isFinite(maxValue)) {
      numeric = Math.min(maxValue, numeric);
    }
    return numeric;
  }

  function cycleGuidanceState(cycleLength, periodLength) {
    var maxPeriodLength = Math.max(1, Math.min(14, cycleLength - 10));
    var safePeriodLength = Math.min(periodLength, maxPeriodLength);
    return {
      invalid: false,
      warning: false,
      adjusted: safePeriodLength !== periodLength,
      periodLength: safePeriodLength,
      periodLong: safePeriodLength > 8,
      cycleShort: cycleLength < 24
    };
  }

  function setDisabledByPeriod(root, isPeriod) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var dependentInputs = root.querySelectorAll("[data-disable-without-period='true']");
    for (var index = 0; index < dependentInputs.length; index++) {
      dependentInputs[index].disabled = !isPeriod;
    }
  }

  function syncPeriodFieldsets(root, isPeriod) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var fieldsets = root.querySelectorAll("[data-period-fields]");
    for (var index = 0; index < fieldsets.length; index++) {
      setNodeHidden(fieldsets[index], !isPeriod);
    }
    setDisabledByPeriod(root, isPeriod);
  }

  function syncMobileMenu(button, menu) {
    var expanded = button.getAttribute("aria-expanded") === "true";
    setNodeHidden(menu, !expanded);
  }

  function bindMobileMenu() {
    var button = document.querySelector("[data-mobile-menu-toggle]");
    var menu = document.querySelector("[data-mobile-menu]");
    if (!button || !menu) {
      return;
    }

    if (button.dataset.mobileMenuBound !== "1") {
      button.dataset.mobileMenuBound = "1";
      button.addEventListener("click", function () {
        var expanded = button.getAttribute("aria-expanded") === "true";
        button.setAttribute("aria-expanded", expanded ? "false" : "true");
        syncMobileMenu(button, menu);
      });
    }

    syncMobileMenu(button, menu);
  }

  // The compact offer is a single row and only appears while the browser has a
  // native prompt to run: the manual home-screen instructions live in settings,
  // where they do not cost first-screen space.
  function syncPWAInstallOffer(offer, state) {
    var safeState = state || {};
    var visible = !!safeState.available &&
      !safeState.installed &&
      !safeState.dismissed &&
      String(safeState.mode || "") === "prompt";
    var installButton = offer.querySelector("[data-pwa-install-action='install']");

    setNodeHidden(offer, !visible);
    if (installButton) {
      installButton.disabled = !!safeState.busy;
    }
  }

  function bindPWAInstallOffer() {
    var offer = document.querySelector("[data-pwa-install-offer]");
    if (!offer) {
      return;
    }

    if (offer.dataset.pwaInstallBound !== "1") {
      offer.dataset.pwaInstallBound = "1";

      var installButton = offer.querySelector("[data-pwa-install-action='install']");
      var dismissButton = offer.querySelector("[data-pwa-install-action='dismiss']");
      if (installButton) {
        installButton.addEventListener("click", function () {
          requestPWAInstallation();
        });
      }
      if (dismissButton) {
        dismissButton.addEventListener("click", function () {
          dismissPWAInstallOffer();
        });
      }

      subscribePWAInstallState(function (state) {
        syncPWAInstallOffer(offer, state);
      });
    }
  }

  function syncPWAInstallSettingsRow(row, state) {
    var safeState = state || {};
    var mode = String(safeState.mode || "");
    var installed = !!safeState.installed;
    var installButton = row.querySelector("[data-pwa-install-action='install']");
    var activeHint = "prompt";

    if (installed) {
      activeHint = "installed";
    } else if (mode === "ios" || mode === "menu") {
      activeHint = mode;
    }

    if (installButton) {
      setNodeHidden(installButton, installed || !safeState.available || mode !== "prompt");
      installButton.disabled = !!safeState.busy;
    }

    var hints = row.querySelectorAll("[data-pwa-install-hint]");
    for (var index = 0; index < hints.length; index++) {
      setNodeHidden(hints[index], hints[index].getAttribute("data-pwa-install-hint") !== activeHint);
    }
  }

  function bindPWAInstallSettingsRow() {
    var row = document.querySelector("[data-pwa-install-settings]");
    if (!row) {
      return;
    }

    if (row.dataset.pwaInstallBound !== "1") {
      row.dataset.pwaInstallBound = "1";

      var installButton = row.querySelector("[data-pwa-install-action='install']");
      if (installButton) {
        installButton.addEventListener("click", function () {
          requestPWAInstallation();
        });
      }

      subscribePWAInstallState(function (state) {
        syncPWAInstallSettingsRow(row, state);
      });
    }
  }

  function syncBinaryToggleState(toggle) {
    if (!toggle || !toggle.querySelector) {
      return;
    }

    var input = toggle.querySelector("[data-binary-toggle-input]");
    var active = !!(input && input.checked);

    toggle.setAttribute("data-active", active ? "true" : "false");
  }

  function bindBinaryToggles(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var toggles = scope.querySelectorAll("[data-binary-toggle]");

    for (var index = 0; index < toggles.length; index++) {
      var toggle = toggles[index];
      var input = toggle.querySelector("[data-binary-toggle-input]");
      if (!input) {
        continue;
      }

      if (toggle.dataset.binaryToggleBound !== "1") {
        toggle.dataset.binaryToggleBound = "1";
        (function (currentToggle, currentInput) {
          currentInput.addEventListener("change", function () {
            syncBinaryToggleState(currentToggle);
          });
        })(toggle, input);
      }

      syncBinaryToggleState(toggle);
    }
  }

  // The avoid-pregnancy warning follows the checked usage_goal radio of its
  // scope. The server already renders it shown or hidden for the saved goal, so
  // the page is right without this script; this keeps it in step while the
  // choice changes before a save, after a draft reset, and when a skip clears it.
  function syncUsageGoalWarning(scope) {
    if (!scope || !scope.querySelector) {
      return;
    }

    var warning = scope.querySelector("[data-usage-goal-avoid-warning]");
    var checked = scope.querySelector("input[name='usage_goal']:checked");
    setNodeHidden(warning, !checked || checked.value !== "avoid_pregnancy");
  }

  function bindUsageGoalWarnings(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var scopes = [];
    if (scope.matches && scope.matches("[data-usage-goal-warning-scope]")) {
      scopes.push(scope);
    }
    var nested = scope.querySelectorAll("[data-usage-goal-warning-scope]");
    for (var nestedIndex = 0; nestedIndex < nested.length; nestedIndex++) {
      scopes.push(nested[nestedIndex]);
    }

    for (var index = 0; index < scopes.length; index++) {
      var current = scopes[index];
      if (current.dataset.usageGoalWarningBound !== "1") {
        current.dataset.usageGoalWarningBound = "1";
        current.addEventListener("change", function (event) {
          if (event.target && event.target.matches && event.target.matches("input[name='usage_goal']")) {
            syncUsageGoalWarning(this);
          }
        });
      }

      syncUsageGoalWarning(current);
    }
  }

  function syncSymptomNameCounter(field) {
    if (!field || !field.querySelector) {
      return;
    }

    var input = field.querySelector("[data-symptom-name-input]");
    var counter = field.querySelector("[data-symptom-name-count]");
    if (!input || !counter) {
      return;
    }

    var maxLength = parseInt(input.getAttribute("maxlength") || "", 10);
    var currentLength = fieldCharacterLength(input.value);
    if (maxLength > 0) {
      counter.textContent = String(currentLength) + "/" + String(maxLength);
      return;
    }

    counter.textContent = String(currentLength);
  }

  function bindSymptomNameCounters(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var fields = scope.querySelectorAll("[data-symptom-name-count]");

    for (var index = 0; index < fields.length; index++) {
      var counter = fields[index];
      var field = typeof counter.closest === "function" ? counter.closest(".settings-symptom-name-field") : null;
      if (!field) {
        continue;
      }

      var input = field.querySelector("[data-symptom-name-input]");
      if (!input) {
        continue;
      }

      if (input.dataset.symptomNameCounterBound !== "1") {
        input.dataset.symptomNameCounterBound = "1";
        input.addEventListener("input", function () {
          var ownerField = typeof this.closest === "function" ? this.closest(".settings-symptom-name-field") : null;
          syncSymptomNameCounter(ownerField);
        });
      }

      syncSymptomNameCounter(field);
    }
  }

  // Removing a saved pregnancy-test result is a button after the radiogroup,
  // not a third radio: the group keeps exactly two results and announces them
  // as two. The button does what the radio used to do — move the hidden "none"
  // carrier — and then fires one change event from that carrier, which is the
  // single signal both day forms already listen to: the dashboard marks itself
  // dirty and autosaves, the calendar editor simply carries the new value into
  // its explicit Save. Nothing here is keyed on which form it sits in.
  function syncPregnancyTestField(field, recorded) {
    var remove = field.querySelector("[data-pregnancy-test-remove]");
    field.setAttribute("data-pregnancy-test-state", recorded ? "recorded" : "absent");
    var empty = field.querySelector("[data-pregnancy-test-empty]");
    if (remove) {
      setNodeHidden(remove, !recorded);
    }
    if (empty) {
      setNodeHidden(empty, recorded);
    }
  }

  function clearPregnancyTestResult(field) {
    var radios = field.querySelectorAll("input[name='pregnancy_test']");
    var carrier = field.querySelector("[data-pregnancy-test-unset]");

    for (var index = 0; index < radios.length; index++) {
      radios[index].checked = false;
    }
    if (!carrier) {
      return;
    }
    carrier.checked = true;
    syncPregnancyTestField(field, false);
    // The button the owner just pressed is now hidden, and focus on a hidden
    // control falls back to the page body. It lands on the first result: the
    // control the removal hands the field back to.
    restoreFocus(radios[0], false);
    carrier.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function bindPregnancyTestFields(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var fields = scope.querySelectorAll("[data-pregnancy-test]");

    for (var index = 0; index < fields.length; index++) {
      var field = fields[index];
      if (field.dataset.pregnancyTestBound === "1") {
        continue;
      }
      field.dataset.pregnancyTestBound = "1";

      field.addEventListener("click", function (event) {
        var button = closestFromEvent(event, "[data-pregnancy-test-remove]");
        if (!button || !this.contains(button)) {
          return;
        }
        clearPregnancyTestResult(this);
      });

      // Picking a result again after a removal must offer the way back out
      // once more, or the removal turns the control into a one-way door until
      // the next page load.
      field.addEventListener("change", function (event) {
        var radio = event.target;
        if (!radio || radio.name !== "pregnancy_test" || !radio.checked) {
          return;
        }
        syncPregnancyTestField(this, radio.value !== "none");
      });
    }
  }

  function temperatureInputMaxLength(input) {
    var maxText = String(input.getAttribute("data-temperature-max") || "").trim();
    return Math.max(maxText.length, 5);
  }

  function normalizeTemperatureInputText(raw, maxLength) {
    var source = String(raw || "").replace(",", ".");
    var normalized = "";
    var dotSeen = false;

    for (var index = 0; index < source.length; index++) {
      var char = source.charAt(index);
      if (char >= "0" && char <= "9") {
        normalized += char;
        continue;
      }
      if (char === "." && !dotSeen) {
        if (!normalized) {
          normalized = "0";
        }
        normalized += ".";
        dotSeen = true;
      }
    }

    if (dotSeen) {
      var parts = normalized.split(".");
      normalized = parts[0] + "." + String(parts[1] || "").slice(0, 2);
    }

    if (isFinite(maxLength) && maxLength > 0 && normalized.length > maxLength) {
      normalized = normalized.slice(0, maxLength);
    }

    return normalized;
  }

  // The field shows the language's own decimal separator (the server renders
  // 98,6 for a Russian page); parsing and range checks run on the dotted form.
  function temperatureInputSeparator(input) {
    return input.getAttribute("data-temperature-separator") === "," ? "," : ".";
  }

  function formatTemperatureNumber(value, separator) {
    var text = value.toFixed(2);
    if (text.indexOf(".") !== -1) {
      text = text.replace(/0+$/, "").replace(/\.$/, "");
    }
    return text.replace(".", separator);
  }

  function parseTemperatureNumber(raw) {
    var value = Number(raw);
    return isFinite(value) ? value : NaN;
  }

  function syncTemperatureInput(input, finalize) {
    if (!input) {
      return true;
    }

    var maxLength = temperatureInputMaxLength(input);
    var raw = String(input.value || "");
    var separator = temperatureInputSeparator(input);
    var canonical = normalizeTemperatureInputText(raw, maxLength);
    var sanitized = canonical.replace(".", separator);
    var minValue = Number(input.getAttribute("data-temperature-min"));
    var maxValue = Number(input.getAttribute("data-temperature-max"));
    var errorMessage = String(input.getAttribute("data-temperature-range-error") || "");
    var numeric = parseTemperatureNumber(canonical);

    if (sanitized !== raw) {
      input.value = sanitized;
    }

    if (!sanitized) {
      input.dataset.temperatureLastValid = "";
      input.setCustomValidity("");
      input.removeAttribute("aria-invalid");
      return true;
    }

    if (isFinite(numeric) && (!isFinite(maxValue) || numeric <= maxValue)) {
      input.dataset.temperatureLastValid = sanitized;
      input.setAttribute("aria-invalid", "false");
    } else if (sanitized) {
      input.removeAttribute("aria-invalid");
    }

    if (!finalize) {
      input.setCustomValidity("");
      input.removeAttribute("aria-invalid");
      return true;
    }

    if (!isFinite(numeric) || (isFinite(minValue) && numeric < minValue) || (isFinite(maxValue) && numeric > maxValue)) {
      input.setCustomValidity(errorMessage);
      input.setAttribute("aria-invalid", "true");
      return false;
    }

    input.value = formatTemperatureNumber(numeric, separator);
    input.dataset.temperatureLastValid = input.value;
    input.setCustomValidity("");
    input.setAttribute("aria-invalid", "false");
    return true;
  }

  function finalizeTemperatureInput(input, reveal) {
    var valid = syncTemperatureInput(input, true);
    if (!valid && reveal && typeof input.reportValidity === "function") {
      input.reportValidity();
    }
    return valid;
  }

  function validateTemperatureInputs(form, reveal) {
    if (!form || !form.querySelectorAll) {
      return true;
    }

    var inputs = form.querySelectorAll("[data-temperature-input]");
    var firstInvalid = null;
    var shouldReveal = reveal !== false;

    for (var index = 0; index < inputs.length; index++) {
      var input = inputs[index];
      if (!syncTemperatureInput(input, true) && !firstInvalid) {
        firstInvalid = input;
      }
    }

    if (!firstInvalid) {
      return true;
    }

    if (shouldReveal && typeof firstInvalid.reportValidity === "function") {
      firstInvalid.reportValidity();
    }
    return false;
  }

  function bindTemperatureInputs(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var inputs = scope.querySelectorAll("[data-temperature-input]");

    for (var index = 0; index < inputs.length; index++) {
      var input = inputs[index];
      var form = input.form;

      if (!input.getAttribute("maxlength")) {
        input.setAttribute("maxlength", String(temperatureInputMaxLength(input)));
      }

      if (input.dataset.temperatureInputBound !== "1") {
        input.dataset.temperatureInputBound = "1";

        input.addEventListener("input", function () {
          syncTemperatureInput(this, false);
        });

        input.addEventListener("blur", function () {
          finalizeTemperatureInput(this, true);
        });

        input.addEventListener("change", function () {
          finalizeTemperatureInput(this, true);
        });
      }

      if (form && form.dataset.temperatureInputsBound !== "1") {
        form.dataset.temperatureInputsBound = "1";
        form.addEventListener("submit", function (event) {
          if (!validateTemperatureInputs(this, true)) {
            event.preventDefault();
          }
        });
      }

      syncTemperatureInput(input, false);
    }
  }

  // Reveals the period-only fields. The toggle's label keeps one text in both
  // states: a checkbox's name must not flip with its own state, the checked
  // state is what announces it. This once also drove a journal preview block,
  // but no template has rendered [data-dashboard-preview] for a long time.
  function syncPeriodToggleState(root) {
    var periodToggle = root.querySelector("[data-period-toggle]");
    var isPeriod = !!(periodToggle && periodToggle.checked);

    syncPeriodFieldsets(root, isPeriod);
  }

  function syncNoteDisclosure(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var disclosures = root.querySelectorAll("[data-note-disclosure]");
    for (var index = 0; index < disclosures.length; index++) {
      var disclosure = disclosures[index];
      var label = disclosure.querySelector("[data-note-disclosure-label]");
      var summary = disclosure.querySelector("summary");
      var notesField = disclosure.querySelector("[data-dashboard-notes]");
      var openText = String(disclosure.getAttribute("data-note-open-text") || "");
      var emptyText = String(disclosure.getAttribute("data-note-empty-text") || "");
      var filledText = String(disclosure.getAttribute("data-note-filled-text") || "");
      var hasNotes = !!(notesField && String(notesField.value || "").trim());
      var isOpen = disclosure.hasAttribute("open");
      if (summary) {
        summary.setAttribute("aria-expanded", isOpen ? "true" : "false");
      }
      if (!label) {
        continue;
      }
      label.textContent = isOpen
        ? openText
        : (hasNotes ? filledText : emptyText);
    }
  }

  function bindNoteDisclosures(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var disclosures = root.querySelectorAll("[data-note-disclosure]");
    for (var index = 0; index < disclosures.length; index++) {
      var disclosure = disclosures[index];
      var summary = disclosure.querySelector("summary");
      if (disclosure.dataset.noteDisclosureBound === "1") {
        continue;
      }
      disclosure.dataset.noteDisclosureBound = "1";
      if (summary) {
        (function (currentDisclosure) {
          summary.addEventListener("click", function (event) {
            event.preventDefault();
            currentDisclosure.open = !currentDisclosure.open;
            syncNoteDisclosure(root);
          });
        })(disclosure);
      }
      disclosure.addEventListener("toggle", function () {
        syncNoteDisclosure(root);
      });
    }
  }

  var ONCE_TIP_URL = "/api/v1/users/current/once-tips";
  var ONCE_TIP_IDS = ["dashboard-first-tour", "sex-section-settings", "cervical-mucus-explainer"];

  function safeLocalStorageGet(key) {
    try {
      return window.localStorage.getItem(key);
    } catch {
      return "";
    }
  }

  function safeLocalStorageRemove(key) {
    try {
      window.localStorage.removeItem(key);
    } catch {
      // Ignore privacy mode failures.
    }
  }

  // postOnceTipShown records the tip on the account the page was rendered
  // for. It resolves true only on a 2xx; every failure is silent, since a tip
  // that is not recorded merely shows once more.
  function postOnceTipShown(tip) {
    var token = csrfTokenFromMeta();
    if (typeof window.fetch !== "function" || !token) {
      return Promise.resolve(false);
    }
    var body = new URLSearchParams();
    body.set("tip", tip);
    var headers = {
      "Content-Type": "application/x-www-form-urlencoded",
      "X-CSRF-Token": token,
      "X-Requested-With": "XMLHttpRequest"
    };
    headers[DAY_FORM_ACCOUNT_HEADER_NAME] = accountBindingFromBody();
    return window.fetch(ONCE_TIP_URL, {
      method: "POST",
      credentials: "same-origin",
      headers: headers,
      body: body.toString()
    }).then(function (response) {
      return !!(response && response.ok);
    }).catch(function () {
      return false;
    });
  }

  // A tip marked in this browser before the account recorded tips is moved to
  // the account, then the local key is removed. Only the current account's key
  // is moved; any other account's is removed by the next signed-out page.
  function migrateLegacyOnceTip(binding, tip) {
    if (!binding) {
      return false;
    }
    var legacyKey = ONCE_TIP_STORAGE_PREFIX + binding + ":" + tip;
    if (safeLocalStorageGet(legacyKey) !== "1") {
      return false;
    }
    postOnceTipShown(tip).then(function (recorded) {
      if (recorded) {
        safeLocalStorageRemove(legacyKey);
      }
    });
    return true;
  }

  // The server renders a tip only while the account has not been shown it, so
  // every tip present here is revealed once and recorded at once.
  function revealOnceTips(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var binding = accountBindingFromBody();
    var migrated = {};
    for (var idIndex = 0; idIndex < ONCE_TIP_IDS.length; idIndex++) {
      migrated[ONCE_TIP_IDS[idIndex]] = migrateLegacyOnceTip(binding, ONCE_TIP_IDS[idIndex]);
    }

    var tips = root.querySelectorAll("[data-once-tip]");
    for (var index = 0; index < tips.length; index++) {
      var tip = tips[index];
      var key = String(tip.getAttribute("data-once-tip") || "").trim();
      if (!key) {
        continue;
      }
      if (migrated[key]) {
        setNodeHidden(tip, true);
        continue;
      }

      setNodeHidden(tip, false);
      postOnceTipShown(key);
    }
  }

  function autosizeNoteField(field) {
    if (!field || !field.style) {
      return;
    }
    field.style.height = "auto";
    field.style.height = Math.min(field.scrollHeight, 320) + "px";
  }

  function bindAutosizeNoteFields(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var fields = scope.querySelectorAll(".dashboard-notes-field");
    for (var index = 0; index < fields.length; index++) {
      var field = fields[index];
      if (field.dataset.autosizeBound !== "1") {
        field.dataset.autosizeBound = "1";
        field.addEventListener("input", function () {
          autosizeNoteField(this);
        });
      }
      autosizeNoteField(field);
    }
  }

  function syncDashboardNotesCounter(group) {
    if (!group || !group.querySelector) {
      return;
    }

    var input = group.querySelector("[data-dashboard-notes]");
    var counter = group.querySelector("[data-dashboard-notes-count]");
    if (!input || !counter) {
      return;
    }

    var maxLength = parseInt(input.getAttribute("maxlength") || "", 10);
    var currentLength = fieldCharacterLength(input.value);
    if (maxLength > 0) {
      counter.textContent = String(currentLength) + "/" + String(maxLength);
      return;
    }

    counter.textContent = String(currentLength);
  }

  function bindDashboardNotesCounters(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var counters = scope.querySelectorAll("[data-dashboard-notes-count]");

    for (var index = 0; index < counters.length; index++) {
      var counter = counters[index];
      var group = typeof counter.closest === "function" ? counter.closest("[data-dashboard-notes-field-group]") : null;
      if (!group) {
        continue;
      }

      var input = group.querySelector("[data-dashboard-notes]");
      if (!input) {
        continue;
      }

      if (input.dataset.dashboardNotesCounterBound !== "1") {
        input.dataset.dashboardNotesCounterBound = "1";
        input.addEventListener("input", function () {
          var ownerGroup = typeof this.closest === "function" ? this.closest("[data-dashboard-notes-field-group]") : null;
          syncDashboardNotesCounter(ownerGroup);
        });
      }

      syncDashboardNotesCounter(group);
    }
  }

  function periodTipPending() {
    return !!document.body && document.body.getAttribute("data-period-tip-pending") === "true";
  }

  function setPeriodTipAcknowledged(scope) {
    if (!scope || !scope.querySelectorAll) {
      return;
    }

    var inputs = scope.querySelectorAll("[data-period-tip-ack]");
    for (var index = 0; index < inputs.length; index++) {
      inputs[index].value = "true";
    }
    if (document.body) {
      document.body.setAttribute("data-period-tip-pending", "false");
    }
  }

  function revealPeriodTip(scope) {
    var message = document.body ? String(document.body.getAttribute("data-period-tip-message") || "").trim() : "";
    var copy = scope && scope.querySelector ? scope.querySelector("[data-period-tip-copy]") : null;

    if (copy) {
      setNodeHidden(copy, false);
    }
    if (!copy && message && typeof window.showToast === "function") {
      window.showToast(message, "ok");
    }
  }

  function maybeAcknowledgePeriodTip(scope) {
    if (!periodTipPending()) {
      return;
    }
    setPeriodTipAcknowledged(scope);
    revealPeriodTip(scope);
  }

  window.__ovumcyMaybeAcknowledgePeriodTip = maybeAcknowledgePeriodTip;

  function showQuickFocus(section) {
    if (!section || !section.classList) {
      return;
    }

    section.classList.add("dashboard-section-quick-focus");
    if (section.__ovumcyQuickFocusTimer) {
      window.clearTimeout(section.__ovumcyQuickFocusTimer);
    }
    section.__ovumcyQuickFocusTimer = window.setTimeout(function () {
      section.classList.remove("dashboard-section-quick-focus");
      section.__ovumcyQuickFocusTimer = 0;
    }, 1800);
  }

  // A link into a collapsed disclosure lands on nothing: a target inside a
  // closed <details> is not rendered, so the browser has nothing to scroll to
  // and the jump silently does nothing. The journal's late-cycle actions point
  // straight at fields that now live behind "More", so every same-page jump
  // opens the disclosures above its target first. No inline handler and no
  // markup of its own — the anchors stay plain links, and a browser without
  // this script still submits and saves everything.
  function openDisclosuresAbove(target) {
    var node = target;
    while (node && node !== document.body) {
      if (node.tagName === "DETAILS" && !node.open) {
        node.open = true;
      }
      node = node.parentNode;
    }
  }

  function revealHashTarget(hash) {
    var id = String(hash || "").replace(/^#/, "");
    var target = id ? document.getElementById(id) : null;
    if (!target) {
      return null;
    }
    openDisclosuresAbove(target);
    return target;
  }

  // Every programmatic scroll asks here whether it may animate, so a jump the
  // reader triggers and a jump the URL triggers honour the same preference: a
  // reader who asked for reduced motion gets the instant jump from both.
  function scrollIntoViewOptions(block) {
    var reduceMotion = Boolean(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
    return reduceMotion ? { block: block } : { block: block, behavior: "smooth" };
  }

  function scrollToHashTarget() {
    var target = revealHashTarget(window.location.hash);
    if (!target || typeof target.scrollIntoView !== "function") {
      return;
    }
    target.scrollIntoView(scrollIntoViewOptions("start"));
  }

  function bindHashDisclosureReveals() {
    if (!document.body || document.body.dataset.hashDisclosureBound === "1") {
      return;
    }
    document.body.dataset.hashDisclosureBound = "1";

    // Opened synchronously on the click, before the browser acts on the link:
    // by the time it looks for the target, the target is rendered and the
    // default jump scrolls to it.
    document.addEventListener("click", function (event) {
      var link = closestFromEvent(event, "a[href^='#']");
      if (!link) {
        return;
      }
      var target = revealHashTarget(link.getAttribute("href"));
      // A link to a plain section leaves focus on the link, or on BODY once the
      // link is gone; the late-cycle actions hand it to the section they name.
      if (target && link.hasAttribute("data-late-cycle-action") && isPrimaryClick(event)) {
        restoreFocus(target);
      }
    });

    // Arriving with the anchor already in the URL — a shared link, a reload,
    // or a jump the browser could not make — needs the scroll as well.
    window.addEventListener("hashchange", function () {
      scrollToHashTarget();
    });
    scrollToHashTarget();
  }

  // A <details> disclosure has no Escape of its own. The goal chip is a popover
  // in effect, so Escape closes it and hands focus back to its summary, where
  // the reader opened it from.
  function bindGoalChipEscape() {
    if (!document.body || document.body.dataset.goalChipEscapeBound === "1") {
      return;
    }
    document.body.dataset.goalChipEscapeBound = "1";

    document.addEventListener("keydown", function (event) {
      if (event.key !== "Escape" || event.defaultPrevented) {
        return;
      }
      var chip = closestFromEvent(event, "details[data-usage-goal-summary]");
      if (!chip || !chip.open) {
        return;
      }
      chip.open = false;
      var summary = chip.querySelector("[data-usage-goal-chip]");
      if (summary && typeof summary.focus === "function") {
        summary.focus();
      }
    });
  }

  function focusSectionControl(section, selector) {
    if (!section || !section.querySelector) {
      return;
    }

    var target = section.querySelector(selector);
    if (!target) {
      return;
    }

    if (target.closest && target.closest("details")) {
      target.closest("details").open = true;
    }
    if (typeof target.focus === "function") {
      target.focus();
    }
    if (typeof section.scrollIntoView === "function") {
      section.scrollIntoView(scrollIntoViewOptions("center"));
    }
    showQuickFocus(section);
  }

  function dashboardAutosaveIndicator(form) {
    if (!form || !form.querySelector) {
      return null;
    }
    return form.querySelector("[data-dashboard-autosave-indicator]");
  }

  function dashboardAutosaveMessage(form, key, fallback) {
    if (!form || !form.getAttribute) {
      return fallback || "";
    }
    return String(form.getAttribute("data-autosave-" + key) || fallback || "");
  }

  // The journal has no save button, so this row is the whole report on the
  // save. Idle says nothing at all — a standing "auto-save is ready" line is
  // noise — and the error state speaks through the neutral retry notice in the
  // save-status region rather than adding a second, terser voice beside it.
  function dashboardIndicatorMessageNode(indicator) {
    var node = indicator.querySelector(".dashboard-autosave-message");
    if (node) {
      return node;
    }
    node = document.createElement("span");
    node.className = "dashboard-autosave-message";
    indicator.insertBefore(node, indicator.firstChild);
    return node;
  }

  function setDashboardAutosaveIndicator(form, key) {
    var indicator = dashboardAutosaveIndicator(form);
    if (!indicator) {
      return;
    }

    indicator.setAttribute("data-autosave-state", key);
    dashboardIndicatorMessageNode(indicator).textContent =
      key === "idle" || key === "error" ? "" : dashboardAutosaveMessage(form, key, "");
    syncDashboardUndoControl(form, indicator);
  }

  // Depth one, in memory only: the snapshot lives on the form node and dies
  // with the page. A day entry is health data — it is never written to
  // localStorage, sessionStorage or any other client store, here or anywhere
  // else in this bundle.
  //
  // The control is created once and left alone. Rebuilding the row on every
  // state change tore it out from under the pointer: clicking Undo blurs
  // whatever field was being typed in, the browser's own change event marks the
  // form dirty, and the row would re-render — so the click landed on a node
  // that no longer existed and the undo never ran (measured in the browser).
  function syncDashboardUndoControl(form, indicator) {
    var existing = indicator.querySelector("[data-dashboard-autosave-undo]");
    var label = String(form.getAttribute("data-autosave-undo") || "").trim();
    var button;

    if (!label || !form.__ovumcyAutosaveUndo) {
      if (existing) {
        existing.remove();
      }
      return;
    }
    if (existing) {
      return;
    }

    button = document.createElement("button");
    // The indicator sits inside the form: a default-type button here would
    // submit it.
    button.type = "button";
    button.className = "autosave-undo-button";
    button.setAttribute("data-dashboard-autosave-undo", "true");
    // Text, not a glyph: the control names itself for screen readers and for
    // keyboard users who reach it by tabbing.
    button.textContent = label;
    indicator.appendChild(button);
  }

  function dashboardFormEntries(form) {
    var entries = [];
    if (!form || typeof window.FormData !== "function") {
      return entries;
    }
    new window.FormData(form).forEach(function (value, name) {
      if (name === "csrf_token") {
        return;
      }
      entries.push([name, String(value)]);
    });
    return entries;
  }

  function dashboardFormState(form, empty) {
    return { entries: dashboardFormEntries(form), empty: !!empty };
  }

  function dashboardStateKey(state) {
    return state ? JSON.stringify(state.entries) : "";
  }

  function captureDashboardPersistedState(form) {
    if (!form || form.__ovumcyPersistedState) {
      return;
    }
    // What the server rendered is, by definition, what the server holds.
    form.__ovumcyPersistedState = dashboardFormState(form, dashboardRenderIsEmpty(form));
  }

  // A day with no saved entry can still render its period ticked from the
  // stored onboarding start; that day is not empty, so undoing back to it must
  // never DELETE the day: a delete withdraws the stored start.
  function dashboardRenderIsEmpty(form) {
    return (
      form.getAttribute("data-today-entry-exists") !== "true" &&
      form.getAttribute("data-today-period-from-stored-start") !== "true"
    );
  }

  function syncRestoredPregnancyTestFields(form) {
    var fields = form.querySelectorAll("[data-pregnancy-test]");
    var checked;

    for (var index = 0; index < fields.length; index++) {
      checked = fields[index].querySelector("input[name='pregnancy_test']:checked");
      syncPregnancyTestField(fields[index], !!checked && checked.value !== "none");
    }
  }

  function restoreDashboardFormState(form, entries) {
    var selected = {};
    var index;
    var control;
    var values;
    var root;

    for (index = 0; index < entries.length; index++) {
      values = selected[entries[index][0]] || [];
      values.push(entries[index][1]);
      selected[entries[index][0]] = values;
    }

    for (index = 0; index < form.elements.length; index++) {
      control = form.elements[index];
      if (!control.name || control.name === "csrf_token" || control.type === "hidden") {
        continue;
      }

      values = selected[control.name] || [];
      if (control.type === "checkbox" || control.type === "radio") {
        control.checked = values.indexOf(control.value) !== -1;
        continue;
      }
      control.value = values.length > 0 ? values[0] : "";
    }

    // Restoring a radio does not fire change, so the pregnancy-test field's own
    // wording and Remove button would keep describing the value that was just
    // undone. Re-derive each from the radio that is checked now.
    syncRestoredPregnancyTestFields(form);

    root = typeof form.closest === "function" ? form.closest("[data-dashboard-editor]") : null;
    root = root || form;
    bindBinaryToggles(root);
    bindDashboardNotesCounters(root);
    syncPeriodToggleState(root);
    syncNoteDisclosure(root);
  }

  function clearDashboardAutosaveTimers(form) {
    if (!form) {
      return;
    }
    if (form.__ovumcyAutosaveTimer) {
      window.clearTimeout(form.__ovumcyAutosaveTimer);
      form.__ovumcyAutosaveTimer = 0;
    }
    if (form.__ovumcyAutosaveResetTimer) {
      window.clearTimeout(form.__ovumcyAutosaveResetTimer);
      form.__ovumcyAutosaveResetTimer = 0;
    }
  }

  function scheduleDashboardAutosaveIdleReset(form) {
    if (!form) {
      return;
    }
    if (form.__ovumcyAutosaveResetTimer) {
      window.clearTimeout(form.__ovumcyAutosaveResetTimer);
    }
    form.__ovumcyAutosaveResetTimer = window.setTimeout(function () {
      setDashboardAutosaveIndicator(form, "idle");
      form.__ovumcyAutosaveResetTimer = 0;
    }, 2200);
  }

  function notifyAutosaveNotice(response) {
    var notice;
    if (!response || typeof response.headers.get !== "function" || typeof window.showToast !== "function") {
      return;
    }
    notice = typeof window.__ovumcyDecodeResponseNoticeHeader === "function"
      ? window.__ovumcyDecodeResponseNoticeHeader(response.headers.get("X-Ovumcy-Notice"))
      : String(response.headers.get("X-Ovumcy-Notice") || "").trim();
    if (!notice) {
      return;
    }
    window.showToast(notice, "error");
  }

  // A day save answers with the server's own sentence about the day: "Saved.",
  // the self-care or fertile-window line, or — after a positive pregnancy test
  // — the prediction pause with its red-flag guidance. The htmx path swaps that
  // fragment into the status region; the autosave runs on fetch, so it reads
  // the body itself and shows the sentence in the same region, the way the
  // calendar editor's swap does. Only the TEXT is adopted: the fragment is
  // parsed, never assigned as markup, and the node is rebuilt by the shared
  // dismissible-status helper, so markup in a response renders as characters.
  // The sentence is the server's; nothing here composes copy. Its kind is the
  // server's too, read from data-status-kind, never inferred from the words.
  function parseServerStatusSuccess(responseText) {
    var doc;
    var status;
    var node;
    if (!responseText || responseText.indexOf("status-ok") === -1 || typeof DOMParser !== "function") {
      return null;
    }
    doc = new DOMParser().parseFromString(responseText, "text/html");
    status = doc.querySelector(".status-ok");
    if (!status) {
      return null;
    }
    node = status.querySelector(".toast-message") || status;
    return {
      message: String(node.textContent || "").trim(),
      kind: String(status.getAttribute("data-status-kind") || "")
    };
  }

  function renderDashboardSaveFeedback(form, responseText) {
    var target = form && form.querySelector ? form.querySelector(".save-status") : null;
    var status = parseServerStatusSuccess(String(responseText || ""));
    var node;
    if (!target || !status || !status.message) {
      return;
    }
    // The header refresh this save started may have come back first, refused
    // because another account holds the session: that notice stays, whichever
    // of the two answers lands last.
    if (saveStatusHoldsAccountChange(target)) {
      return;
    }
    // A neutral status only says the day was saved, which the journal's own
    // indicator has already said; the dashboard does not say it twice. It also
    // says nothing about the earlier save, so whatever that one left in the
    // region — the persistent pregnancy-pause sentence included, which no timer
    // ever clears — is withdrawn: the region reflects the latest save.
    if (status.kind === "neutral") {
      withdrawSuccessStatus(target);
      return;
    }
    node = document.createElement("div");
    node.className = "status-ok";
    // The rebuilt node keeps a persistent kind, so the shared clear scheduler
    // leaves the safety sentence up until it is dismissed.
    if (status.kind === "persistent") {
      node.setAttribute("data-status-kind", "persistent");
    }
    node.textContent = status.message;
    target.replaceChildren(node);
    scheduleClearSuccessStatus(target);
  }

  function readDashboardSaveFeedback(response) {
    if (!response || typeof response.text !== "function") {
      return Promise.resolve("");
    }
    return response.text().catch(function () {
      return "";
    });
  }

  // A save states only the fields that differ from what the server is known to
  // hold, each beside that base (dayPatchEntries). unbasedNames are the fields
  // an own save still on the wire is writing: their base is not known yet.
  function buildDashboardAutosaveBody(form, unbasedNames) {
    var entries = [];
    captureDashboardPersistedState(form);
    new window.FormData(form).forEach(function (value, name) {
      entries.push([name, String(value)]);
    });
    return new URLSearchParams(dayPatchEntries(entries, form.__ovumcyPersistedState.entries, unbasedNames));
  }

  function dashboardRequestHeaders(form) {
    var headers = {
      "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8",
      "HX-Request": "true"
    };
    var tokenMeta = document.querySelector('meta[name="csrf-token"]');
    var timezone = currentClientTimezone();

    if (tokenMeta) {
      headers["X-CSRF-Token"] = tokenMeta.getAttribute("content") || "";
    }
    if (timezone) {
      headers[TIMEZONE_HEADER_NAME] = timezone;
    }
    if (currentPageLanguage()) {
      headers[PAGE_LANGUAGE_HEADER_NAME] = currentPageLanguage();
    }
    // The account the page was rendered for rides on every request, the
    // body-less undo DELETE included: the server refuses a day write from a
    // page rendered for another account, and one that names no account at all.
    var account = form && form.querySelector ? form.querySelector('input[name="day_form_account"]') : null;
    if (account) {
      headers[DAY_FORM_ACCOUNT_HEADER_NAME] = account.value || "";
    }
    return headers;
  }

  function clearDashboardSaveNotice(form) {
    var target = form && form.querySelector ? form.querySelector(".save-status") : null;
    var notice = target ? target.querySelector("[data-day-save-failed]") : null;
    if (notice) {
      notice.remove();
    }
  }

  // A save that did not land is a transport event, not a finding about the
  // owner's body: it reuses the day editor's neutral notice with its retry, and
  // it leaves every typed value exactly where it is. Nothing is retried behind
  // the owner's back — the runner stops until they press retry or type again,
  // so an unreachable instance is not hammered every two seconds.
  //
  // A 403 from the CSRF check is the token this page holds having gone stale (see
  // refreshCSRFToken): the notice is rendered first, and the token is
  // re-read behind it so the retry the notice offers carries a valid one.
  function failDashboardAutosave(form, responseText, status) {
    var refusal = readServerRefusal(status, responseText);
    var parsed = refusal.error;
    var message = parsed ? String(parsed.text || "").trim() : "";

    form.__ovumcyAutosaveFailed = true;
    setDashboardAutosaveIndicator(form, "error");
    if (message) {
      renderDaySaveFailure(form, message, "rejected", parsed.key);
    } else {
      renderDaySaveUnreachable(form);
    }
    refreshAfterCSRFRefusal(refusal);
  }

  // Pick the HTTP verb from whichever hx-* attribute the form uses so the
  // autosave fetch tracks the canonical REST verb declared in the template
  // (PUT for /api/v1/days/{date} upsert, falling back to POST / action for
  // legacy or non-HTMX forms).
  function dashboardAutosaveEndpoint(form) {
    var hxVerbs = ["hx-put", "hx-patch", "hx-delete", "hx-post"];
    var endpoint = {
      method: "POST",
      url: String(form.getAttribute("action") || "").trim()
    };
    var hxValue;

    for (var verbIndex = 0; verbIndex < hxVerbs.length; verbIndex += 1) {
      hxValue = form.getAttribute(hxVerbs[verbIndex]);
      if (hxValue) {
        endpoint.method = hxVerbs[verbIndex].substring(3).toUpperCase();
        endpoint.url = String(hxValue).trim();
        break;
      }
    }
    // The form's hx-put is the full write a submit without this script sends;
    // the script sends only what changed, which is the partial write.
    if (endpoint.method === "PUT") {
      endpoint.method = "PATCH";
    }
    return endpoint;
  }

  var dashboardStatusRefreshToken = 0;

  function dashboardStateValue(state, name) {
    var entries = state ? state.entries : [];
    for (var index = 0; index < entries.length; index++) {
      if (entries[index][0] === name) {
        return entries[index][1];
      }
    }
    return "";
  }

  // The blocks of the status header that are computed from the saved days, and
  // so can change when a pregnancy-test result does: a positive result pauses
  // the predictions (status line, ribbon, banner, warnings, explainer), and
  // removing it resumes them. Each is addressed by its own hook and replaced on
  // its own. The goal chip beside them is a live <details> with htmx-driven
  // forms inside it, and a node cloned out of a fetched page is never
  // htmx-processed — so nothing around these blocks is ever swapped. None of
  // them holds a form or an hx-* control (only plain links), so the clones need
  // no htmx.process() or re-initialisation. Order is the template's order: a
  // block that appears or disappears is placed after the nearest block before it.
  // The disclaimer is static and listed only as that anchor.
  var DASHBOARD_PREGNANCY_ALWAYS_PRESENT = [
    { selector: "[data-dashboard-cycle-ring]", inPlace: false },
    { selector: "[data-dashboard-cycle-day]", inPlace: false },
    { selector: "[data-dashboard-status-line]", inPlace: true }
  ];
  var DASHBOARD_PREGNANCY_ORDERED = [
    { selector: "[data-dashboard-cycle-ribbon]", anchorOnly: false },
    { selector: "[data-dashboard-prediction-explainer]", anchorOnly: false },
    { selector: "[data-dashboard-reminder-banner]", anchorOnly: false },
    { selector: "[data-dashboard-cycle-warnings]", anchorOnly: false },
    { selector: "[data-dashboard-prediction-disclaimer]", anchorOnly: true },
    { selector: "[data-dashboard-factor-hint]", anchorOnly: false }
  ];

  function syncDashboardDataAttributes(current, next) {
    var index;
    var name;

    for (index = current.attributes.length - 1; index >= 0; index--) {
      name = current.attributes[index].name;
      if (name.indexOf("data-") === 0 && !next.hasAttribute(name)) {
        current.removeAttribute(name);
      }
    }
    for (index = 0; index < next.attributes.length; index++) {
      name = next.attributes[index].name;
      if (name.indexOf("data-") === 0) {
        current.setAttribute(name, next.attributes[index].value);
      }
    }
  }

  // A node taken out of a fetched page arrives with its entrance animation
  // class: left on, the block would fade in again as if the page had loaded.
  function importDashboardNode(node) {
    var clone = document.importNode(node, true);
    var revealed;

    if (clone.classList) {
      clone.classList.remove("reveal");
    }
    if (typeof clone.querySelectorAll === "function") {
      revealed = clone.querySelectorAll(".reveal");
      for (var index = 0; index < revealed.length; index++) {
        revealed[index].classList.remove("reveal");
      }
    }
    return clone;
  }

  function dashboardSwappableSelectors() {
    var selectors = DASHBOARD_PREGNANCY_ALWAYS_PRESENT.map(function (block) {
      return block.selector;
    });
    DASHBOARD_PREGNANCY_ORDERED.forEach(function (block) {
      if (!block.anchorOnly) {
        selectors.push(block.selector);
      }
    });
    return selectors;
  }

  // What the swap is about to replace may hold the keyboard focus (a link in
  // the warnings block); the replaced node takes focus with it to the body.
  // Remember which block held it and what the focused element was, by its href
  // or its data-* hooks, so the equivalent element in the new block can have it.
  function captureDashboardBlockFocus(header) {
    var active = document.activeElement;
    var selectors = dashboardSwappableSelectors();
    var block;
    var hooks = [];

    if (!active || active === document.body || !header.contains(active)) {
      return null;
    }
    for (var index = 0; index < selectors.length; index++) {
      block = header.querySelector(selectors[index]);
      if (!block || !block.contains(active)) {
        continue;
      }
      if (block !== active) {
        for (var attrIndex = 0; attrIndex < active.attributes.length; attrIndex++) {
          if (active.attributes[attrIndex].name.indexOf("data-") === 0) {
            hooks.push({ name: active.attributes[attrIndex].name, value: active.attributes[attrIndex].value });
          }
        }
      }
      return {
        selector: selectors[index],
        tag: active.tagName,
        href: block === active ? null : active.getAttribute("href"),
        hooks: hooks
      };
    }
    return null;
  }

  // The same href wins across every candidate first; only then a shared hook,
  // by name AND value, because several links in one block can share a hook
  // name (data-late-cycle-action) and differ only by what it says.
  function equivalentDashboardFocusTarget(block, saved) {
    var candidates = block.querySelectorAll("*");
    var candidate;

    for (var index = 0; index < candidates.length; index++) {
      candidate = candidates[index];
      if (
        candidate.tagName === saved.tag &&
        saved.href !== null &&
        candidate.getAttribute("href") === saved.href
      ) {
        return candidate;
      }
    }
    for (var hookPass = 0; hookPass < candidates.length; hookPass++) {
      candidate = candidates[hookPass];
      if (candidate.tagName !== saved.tag) {
        continue;
      }
      for (var hookIndex = 0; hookIndex < saved.hooks.length; hookIndex++) {
        if (candidate.getAttribute(saved.hooks[hookIndex].name) === saved.hooks[hookIndex].value) {
          return candidate;
        }
      }
    }
    return null;
  }

  // Focus follows the owner's place: the same link, or the same hook, in the
  // new block. With no equivalent, the block itself takes it (tabindex -1 only
  // here, so it is focusable by script and never a tab stop); a block the
  // server dropped hands it to the status line, which is always there.
  function restoreDashboardBlockFocus(header, saved) {
    var block;
    var target;

    if (!saved) {
      return;
    }
    block = header.querySelector(saved.selector) || header.querySelector("[data-dashboard-status-line]");
    if (!block) {
      return;
    }
    target = block.matches(saved.selector) ? equivalentDashboardFocusTarget(block, saved) : null;
    if (!target) {
      target = block;
      if (!block.hasAttribute("tabindex")) {
        block.setAttribute("tabindex", "-1");
        block.addEventListener(
          "blur",
          function () {
            block.removeAttribute("tabindex");
          },
          { once: true }
        );
      }
    }
    if (typeof target.focus === "function") {
      target.focus();
    }
  }

  function swapDashboardPregnancyBlocks(header, nextHeader) {
    var previous = null;
    var savedFocus = captureDashboardBlockFocus(header);

    syncDashboardDataAttributes(header, nextHeader);

    // The status line is a live region: it keeps its node and takes the new
    // content, because a region that is itself inserted is not announced.
    DASHBOARD_PREGNANCY_ALWAYS_PRESENT.forEach(function (block) {
      var existing = header.querySelector(block.selector);
      var fresh = nextHeader.querySelector(block.selector);
      if (!existing || !fresh) {
        return;
      }
      if (!block.inPlace) {
        existing.replaceWith(importDashboardNode(fresh));
        return;
      }
      syncDashboardDataAttributes(existing, fresh);
      while (existing.firstChild) {
        existing.removeChild(existing.firstChild);
      }
      for (var child = fresh.firstChild; child; child = child.nextSibling) {
        existing.appendChild(importDashboardNode(child));
      }
    });

    DASHBOARD_PREGNANCY_ORDERED.forEach(function (block) {
      var existing = header.querySelector(block.selector);
      var fresh = block.anchorOnly ? null : nextHeader.querySelector(block.selector);
      var clone;

      if (!block.anchorOnly) {
        if (fresh) {
          clone = importDashboardNode(fresh);
          if (existing) {
            existing.replaceWith(clone);
          } else if (previous) {
            previous.after(clone);
          } else {
            header.appendChild(clone);
          }
          existing = clone;
        } else if (existing) {
          existing.remove();
          existing = null;
        }
      }
      previous = existing || previous;
    });

    restoreDashboardBlockFocus(header, savedFocus);
  }

  // The status header is computed server-side from the saved days, and a
  // pregnancy-test result is one of the inputs. The journal itself updates as
  // the owner clicks, so the dashboard page is fetched again and only the
  // dependent blocks above are swapped: the form, its focus and the goal chip
  // stay as they are. Newest request wins; a refresh that fails for any other
  // reason leaves the header as it was, since the save itself already succeeded.
  // The binding the page's day form carries names the account the page was
  // rendered for. A page fetched after another account signed in carries that
  // account's binding; one carrying none is not this page's either.
  function dashboardPageAccountBinding(root) {
    var input = root ? root.querySelector("[data-dashboard-save-form] input[name='day_form_account']") : null;
    return input ? String(input.value || "") : "";
  }

  // The refresh names the account its answer is meant for, and the server
  // refuses it with this key when another account holds the session by now,
  // sending none of that account's page. The key rides the JSON envelope the
  // refusal answers with, as no HTMX request asked for a fragment.
  var DASHBOARD_PAGE_ACCOUNT_REFUSAL = "day form page account changed";

  // The structured key of the JSON envelope is read, as the restore client does;
  // the top-level string is consulted only when the envelope carries no detail.
  function dashboardRefusalIsAccountChange(body) {
    var parsed;
    var key;
    try {
      parsed = JSON.parse(String(body || ""));
    } catch {
      return false;
    }
    if (!parsed || typeof parsed !== "object") {
      return false;
    }
    key = parsed.error_detail && typeof parsed.error_detail === "object" ? parsed.error_detail.key : parsed.error;
    return key === DASHBOARD_PAGE_ACCOUNT_REFUSAL;
  }

  // The header this page shows could not be refreshed because the session now
  // belongs to another account. Nothing is painted, and the owner is told why in
  // the journal's own status area, in place of a refresh that would otherwise
  // just never come. The entry the owner typed stays where it is.
  //
  // The save that triggered the refresh did land, so the notice is not tagged as
  // a rejected save and the indicator no longer claims "Saved" beside a notice
  // about another account. The notice stays until the next save starts, like
  // any other: that save is refused with its own account-changed notice, which
  // replaces this one.
  //
  // A conflict choice's read of the stored day is refused the same way, on
  // either day form: it names its form. Each day form carries the copy, since
  // the refusal's JSON envelope carries a key and no text; the server's own
  // text (serverText) stands in only for a form without it.
  function noteDashboardRefreshAccountChanged(dayForm, serverText) {
    var form = dayForm || document.querySelector("[data-dashboard-save-form]");
    var message = form ? String(form.getAttribute("data-day-open-refused-text") || serverText || "").trim() : "";
    var indicator;

    if (message && renderDaySaveFailure(form, message, "account-changed", OPEN_ACCOUNT_CHANGED_NOTICE_KEY)) {
      indicator = dashboardAutosaveIndicator(form);
      // Only the settled "Saved" is withdrawn: a save already running again
      // keeps its own state.
      if (indicator && indicator.getAttribute("data-autosave-state") === "saved") {
        setDashboardAutosaveIndicator(form, "idle");
      }
    }
    return false;
  }

  // The period tick moves the cycle day, the ribbon and the phase line just
  // as a pregnancy-test result does; both save paths ask this after a write.
  function refreshDashboardStatusHeaderIfMoved(previousState, sentState) {
    if (previousState && (
      dashboardStateValue(sentState, "pregnancy_test") !== dashboardStateValue(previousState, "pregnancy_test") ||
      dashboardStateValue(sentState, "is_period") !== dashboardStateValue(previousState, "is_period")
    )) {
      refreshDashboardStatusHeader();
    }
  }

  function refreshDashboardStatusHeader() {
    var current = document.querySelector("[data-dashboard-status-header]");
    var headers;
    var token;
    var pageBinding;

    if (!current || typeof window.fetch !== "function" || typeof window.DOMParser !== "function") {
      return Promise.resolve(false);
    }

    dashboardStatusRefreshToken += 1;
    token = dashboardStatusRefreshToken;
    headers = dashboardRequestHeaders();
    delete headers["Content-Type"];
    delete headers["HX-Request"];
    headers.Accept = "text/html";
    // A GET of the dashboard carries the binding only from the script (this
    // refresh and a conflict choice's reload): plain navigation sends none and
    // is answered as ever.
    pageBinding = dashboardPageAccountBinding(document);
    if (pageBinding) {
      headers[DAY_FORM_ACCOUNT_HEADER_NAME] = pageBinding;
    }

    return window.fetch(window.location.pathname + window.location.search, {
      method: "GET",
      credentials: "same-origin",
      headers: headers
    }).then(function (response) {
      if (reloadOnRefreshHeader(response)) {
        return { text: "", refused: false };
      }
      if (response.ok) {
        return response.text().then(function (text) {
          return { text: text, refused: false };
        });
      }
      if (response.status === 409 && typeof response.text === "function") {
        return response.text().then(function (body) {
          return { text: "", refused: dashboardRefusalIsAccountChange(body) };
        });
      }
      return { text: "", refused: false };
    }).then(function (result) {
      var text = result.text;
      var fetched;
      var binding;
      var fetchedBinding;
      var next;
      var latest;

      if (dashboardStatusRefreshToken !== token) {
        return false;
      }
      if (result.refused) {
        return noteDashboardRefreshAccountChanged();
      }
      if (!text) {
        return false;
      }
      fetched = new window.DOMParser().parseFromString(text, "text/html");
      // The GET runs under whichever account holds the cookie now; the server
      // refuses it when that is not this page's, and this comparison holds the
      // line if it ever answers anyway. A header rendered for another account is
      // never painted into this page. A page that names no account at all (the
      // sign-in page, after the session ended) is not a change of account and
      // stays quiet.
      binding = dashboardPageAccountBinding(document);
      fetchedBinding = dashboardPageAccountBinding(fetched);
      if (!binding || fetchedBinding !== binding) {
        return fetchedBinding && binding ? noteDashboardRefreshAccountChanged() : false;
      }
      next = fetched.querySelector("[data-dashboard-status-header]");
      latest = document.querySelector("[data-dashboard-status-header]");
      if (!next || !latest) {
        return false;
      }
      swapDashboardPregnancyBlocks(latest, next);
      return true;
    }).catch(function () {
      return false;
    });
  }

  // Two channels save the same day — the autosave fetch and an htmx Save —
  // and their answers arrive in either order. Each save draws a number from
  // one counter when it goes out; an accepted answer becomes the base only if
  // no later save's answer already did, so an older answer arriving last
  // cannot put back a value a newer save replaced (the next edit would send
  // that stale value as its base and be refused as a conflict).
  function nextDaySaveSequence(form) {
    form.__ovumcyDaySaveSequence = (form.__ovumcyDaySaveSequence || 0) + 1;
    return form.__ovumcyDaySaveSequence;
  }

  function acceptDaySaveSequence(form, sequence) {
    if ((sequence || 0) < (form.__ovumcyDayBaseSequence || 0)) {
      return false;
    }
    form.__ovumcyDayBaseSequence = sequence || 0;
    return true;
  }

  // An answer to a save older than the one the base already holds is about a
  // state no longer on the page: the newer save carried everything typed up to
  // it. Whatever it says — a refusal, a conflict, an unreachable server — it
  // changes neither the indicator nor the notice, and stops nothing.
  function isStaleDaySaveAnswer(form, sequence) {
    return (sequence || 0) < (form.__ovumcyDayBaseSequence || 0);
  }

  // Except that the account changed: no newer save can land under another
  // account either, so that refusal is shown whichever save it answers.
  function dayRefusalIsAccountChange(responseText) {
    var parsed = parseServerStatusError(String(responseText || ""));
    return !!(parsed && isAccountChangedNoticeKey(parsed.key)) || dashboardRefusalIsAccountChange(responseText);
  }

  function staleDayRefusalIgnored(form, sequence, responseText) {
    return isStaleDaySaveAnswer(form, sequence) && !dayRefusalIsAccountChange(responseText);
  }

  // The htmx save's failure renderers run on both sides of promoteDaySaveBase
  // (htmx fires responseError before afterRequest, sendError after it), so the
  // verdict is read from the sequence still in flight, or from the one the
  // answered request left behind.
  function htmxDaySaveRefusalIgnored(form, responseText) {
    var stale = form.__ovumcyDayPatchSentSequence
      ? isStaleDaySaveAnswer(form, form.__ovumcyDayPatchSentSequence)
      : !!form.__ovumcyDayPatchAnswerStale;
    return stale && !dayRefusalIsAccountChange(responseText);
  }

  window.__ovumcyHtmxDaySaveRefusalIgnored = htmxDaySaveRefusalIgnored;

  function runDashboardAutosave(form, mode) {
    var requestVersion;
    var sentSequence;
    var endpoint;
    var url;
    var method;
    var headers;
    var body;
    var previousState;
    var sentState;

    if (!form || form.dataset.autosaveDirty !== "true") {
      return Promise.resolve(true);
    }
    if (form.__ovumcyAutosaveInFlight) {
      return form.__ovumcyAutosaveInFlight;
    }

    clearDashboardAutosaveTimers(form);
    if (!validateTemperatureInputs(form, false)) {
      setDashboardAutosaveIndicator(form, "invalid");
      scheduleDashboardAutosaveIdleReset(form);
      return Promise.resolve(false);
    }
    clearDashboardSaveNotice(form);
    setDashboardAutosaveIndicator(form, "saving");

    requestVersion = form.__ovumcyAutosaveVersion || 0;
    captureDashboardPersistedState(form);
    previousState = form.__ovumcyPersistedState;
    endpoint = dashboardAutosaveEndpoint(form);
    method = endpoint.method;
    url = endpoint.url;
    headers = dashboardRequestHeaders(form);
    body = buildDashboardAutosaveBody(form);
    // What is on the wire is what the server will hold: snapshot it here, and
    // promote it to "persisted" only once the server has said yes.
    sentState = dashboardFormState(form, false);
    sentSequence = nextDaySaveSequence(form);

    // Which edit is on the wire, readable from outside this call: the unload
    // flush has to know whether the open request already carries the newest
    // body or an older one, and which fields it is writing.
    form.__ovumcyAutosaveInFlightVersion = requestVersion;
    form.__ovumcyAutosaveInFlightState = sentState;
    // Every save rides a keepalive request, not only the unload flush: a save
    // the debounce already put on the wire is one the owner has seen start, and
    // a reload or a closed tab must not cancel it. One request carries the
    // edit; nothing is re-sent behind it. The body stays well inside the
    // browser's 64 KiB keepalive budget — the note is capped at 2000
    // characters, under 18 KiB URL-encoded.
    form.__ovumcyAutosaveInFlight = window.fetch(url, {
      method: method,
      credentials: "same-origin",
      keepalive: true,
      headers: headers,
      body: body.toString()
    }).then(function (response) {
      reloadOnRefreshHeader(response);
      if (!response.ok) {
        return response.text().catch(function () {
          return "";
        }).then(function (text) {
          if (staleDayRefusalIgnored(form, sentSequence, text)) {
            return true;
          }
          failDashboardAutosave(form, text, response.status);
          return false;
        });
      }
      notifyAutosaveNotice(response);
      if ((form.__ovumcyAutosaveVersion || 0) === requestVersion) {
        delete form.dataset.autosaveDirty;
      }
      // Undo goes back one step, to the state the server held before this
      // save. Undoing an undo is not offered: depth stays at one. A save that
      // carried no change — a blur can fire one — is not a step, so it leaves
      // the existing step back alone instead of collapsing it onto itself.
      // An answer older than one already accepted moves neither the base nor
      // the step back: the newer save's are the current ones.
      if (acceptDaySaveSequence(form, sentSequence)) {
        if (mode === "undo") {
          form.__ovumcyAutosaveUndo = null;
        } else if (previousState && dashboardStateKey(sentState) !== dashboardStateKey(previousState)) {
          form.__ovumcyAutosaveUndo = previousState;
        }
        form.__ovumcyPersistedState = sentState;
        if (typeof window.__ovumcyApplyPeriodOffConfirmHeader === "function") {
          window.__ovumcyApplyPeriodOffConfirmHeader(form, response.headers.get("X-Ovumcy-Period-Off-Confirm"), response.headers.get("X-Ovumcy-Period-Off-Confirm-Key"));
        }
      }
      form.__ovumcyAutosaveFailed = false;
      setDashboardAutosaveIndicator(form, "saved");
      refreshDashboardStatusHeaderIfMoved(previousState, sentState);
      return readDashboardSaveFeedback(response).then(function (text) {
        renderDashboardSaveFeedback(form, text);
        return true;
      });
    }).catch(function () {
      if (staleDayRefusalIgnored(form, sentSequence, "")) {
        return true;
      }
      failDashboardAutosave(form, "");
      return false;
    }).finally(function () {
      form.__ovumcyAutosaveInFlight = null;
      form.__ovumcyAutosaveInFlightVersion = 0;
      form.__ovumcyAutosaveInFlightState = null;
      if (form.dataset.autosaveDirty === "true" && !form.__ovumcyAutosaveFailed) {
        form.__ovumcyAutosaveTimer = window.setTimeout(function () {
          runDashboardAutosave(form);
        }, 2000);
      }
      // An edit that held the page across midnight has landed on the day the
      // page shows; with nothing left outstanding, move to the new day.
      reloadDashboardOnNewDay();
    });

    return form.__ovumcyAutosaveInFlight;
  }

  // The item-32 safety rail: only a control the owner actually touched marks
  // the form dirty, and only a dirty form is ever sent. An untouched dashboard
  // therefore issues no request at all, and no default value is ever recorded
  // as an observation about the day.
  function markDashboardAutosaveDirty(form) {
    if (!form) {
      return;
    }
    captureDashboardPersistedState(form);
    form.__ovumcyAutosaveVersion = (form.__ovumcyAutosaveVersion || 0) + 1;
    form.dataset.autosaveDirty = "true";
    form.__ovumcyAutosaveFailed = false;
    if (form.__ovumcyAutosaveInFlight) {
      return;
    }
    // The row reports saves, not keystrokes: an edit leaves the last outcome
    // standing until the next save replaces it. Rewriting it on every change
    // reflowed the row under the pointer — clicking Undo blurs the field being
    // typed in, the browser's change event lands first, the row re-laid out and
    // the click hit the container instead of the button (measured in the
    // browser: the click's target was the indicator DIV).
    if (form.__ovumcyAutosaveTimer) {
      window.clearTimeout(form.__ovumcyAutosaveTimer);
    }
    form.__ovumcyAutosaveTimer = window.setTimeout(function () {
      runDashboardAutosave(form);
    }, 2000);
  }

  function handleDashboardQuickAction(root, action) {
    var periodToggle = root.querySelector("[data-period-toggle]");
    var moodSection = root.querySelector("[data-dashboard-section='mood']");
    var symptomSection = root.querySelector("[data-dashboard-section='symptoms']");
    var periodWasTicked;

    switch (action) {
      case "period":
        if (!periodToggle) {
          return;
        }
        // The owner's own click, so an un-tick with a question is held by it.
        periodWasTicked = periodToggle.checked;
        periodToggle.click();
        if (!periodWasTicked && periodToggle.checked) {
          maybeAcknowledgePeriodTip(root);
        }
        break;
      case "mood":
        focusSectionControl(moodSection, "input[name='mood']:checked, input[name='mood']");
        break;
      case "symptom":
        focusSectionControl(symptomSection, "input[name='symptom_ids']:checked, input[name='symptom_ids']");
        break;
    }
  }

  // Outcome-independent by design: the indicator row reports save state, and a
  // failure is reported by the save-status swap instead. The finalizer only
  // stands the row down.
  function finalizeDashboardManualSave(form) {
    if (!form) {
      return;
    }
    clearDashboardAutosaveTimers(form);
    delete form.dataset.autosaveDirty;
    setDashboardAutosaveIndicator(form, "idle");
  }

  window.__ovumcyFinalizeDashboardManualSave = finalizeDashboardManualSave;

  // The retry the failure notice offers re-enters this runner rather than
  // asking htmx to submit the form: one save mechanism per form.
  function retryDashboardAutosave(form) {
    if (!form) {
      return Promise.resolve(false);
    }
    clearDashboardAutosaveTimers(form);
    form.__ovumcyAutosaveFailed = false;
    form.dataset.autosaveDirty = "true";
    return runDashboardAutosave(form);
  }

  window.__ovumcyRetryDashboardAutosave = retryDashboardAutosave;

  // Undoing the first save of a day that was empty cannot be expressed as
  // another upsert: an empty entry is an absent entry, so the undo issues the
  // same DELETE the "clear today" action does.
  function runDashboardUndoClear(form, undoState) {
    var url = String(form.getAttribute("data-autosave-clear-url") || "").trim();
    if (!url) {
      return Promise.resolve(false);
    }

    var sentSequence = nextDaySaveSequence(form);
    setDashboardAutosaveIndicator(form, "saving");
    form.__ovumcyAutosaveInFlight = window.fetch(url, {
      method: "DELETE",
      credentials: "same-origin",
      // Started is started: like every autosave, the undo outlives the page.
      keepalive: true,
      headers: dashboardRequestHeaders(form)
    }).then(function (response) {
      reloadOnRefreshHeader(response);
      if (!response.ok) {
        return response.text().catch(function () {
          return "";
        }).then(function (text) {
          if (staleDayRefusalIgnored(form, sentSequence, text)) {
            return true;
          }
          failDashboardAutosave(form, text, response.status);
          return false;
        });
      }
      delete form.dataset.autosaveDirty;
      if (acceptDaySaveSequence(form, sentSequence)) {
        form.__ovumcyPersistedState = undoState;
      }
      form.__ovumcyAutosaveFailed = false;
      setDashboardAutosaveIndicator(form, "saved");
      // The day is gone server-side, and the page around the journal (cycle
      // day, warnings, the clear action itself) was rendered against it. The
      // clear endpoint asks for the dashboard back; honor it.
      reloadDashboardAfterUndo(response);
      return true;
    }).catch(function () {
      if (staleDayRefusalIgnored(form, sentSequence, "")) {
        return true;
      }
      failDashboardAutosave(form, "");
      return false;
    }).finally(function () {
      form.__ovumcyAutosaveInFlight = null;
    });

    return form.__ovumcyAutosaveInFlight;
  }

  function reloadDashboardAfterUndo(response) {
    var target = response && response.headers && typeof response.headers.get === "function"
      ? String(response.headers.get("HX-Redirect") || "").trim()
      : "";
    if (!target || typeof window.location.assign !== "function") {
      return;
    }
    window.location.assign(target);
  }

  function runDashboardUndo(form) {
    var undoState = form ? form.__ovumcyAutosaveUndo : null;
    if (!undoState) {
      return Promise.resolve(false);
    }

    clearDashboardAutosaveTimers(form);
    clearDashboardSaveNotice(form);
    // Depth one: the step back is consumed by taking it.
    form.__ovumcyAutosaveUndo = null;
    restoreDashboardFormState(form, undoState.entries);

    if (undoState.empty) {
      return runDashboardUndoClear(form, undoState);
    }

    form.__ovumcyAutosaveVersion = (form.__ovumcyAutosaveVersion || 0) + 1;
    form.dataset.autosaveDirty = "true";
    form.__ovumcyAutosaveFailed = false;
    // Same path, same status surface: an undo that fails is reported exactly
    // like a save that fails.
    return runDashboardAutosave(form, "undo");
  }

  function isDashboardSaveForm(form) {
    return !!(form && form.matches && form.matches("[data-dashboard-save-form]"));
  }

  // One request that outlives the page. Nothing is sent from `beforeunload`:
  // it fires before the owner answers the leave prompt, and a body sent from a
  // page that then stays is on the wire unordered against every save made
  // after it — an older body landing last reverts a newer commit. Every unload
  // write goes out from `pagehide`, which fires only once the page is really
  // going (a cancelled leave never reaches it).
  function sendKeepaliveOnPageHide(request) {
    window.fetch(request.url, {
      method: request.method,
      credentials: "same-origin",
      keepalive: true,
      headers: request.headers,
      body: request.body
    }).catch(function () {
      // The page is leaving; there is no surface left to report to.
    });
  }

  // The page going away is the last chance the newest journal value gets, and
  // the ordinary runner cannot take it: while a save is open it hands back that
  // pending promise, which carries the older body. An edit made in that window
  // bumps the version and queues nothing — the only thing that would ever send
  // it is the re-arm in the runner's `finally`, a 2 s timer no unload survives.
  // So a newer version leaves on its own keepalive request.
  //
  // This is the dashboard form's ONLY unload writer. The form carries hx-put,
  // so an htmx submit (Enter in a field) can be open too, carrying the form as
  // it stood when it went out; that XMLHttpRequest dies with the page. What
  // goes out in its place is the form as it stands now — the journal autosaves,
  // so the newest value typed is the one owed — on one request, never the htmx
  // snapshot beside it: two unordered writes let the older one land last.
  //
  // The day write is idempotent, so a version this flush already sent is not
  // taken off the dirty ledger: should the page come back from the
  // back/forward cache, the normal path re-sending the same body costs
  // nothing, while clearing dirty here against a request whose outcome nobody
  // will see could lose the edit twice.
  //
  // The open request and this one are unordered. A field the open request is
  // writing leaves here without a base: whichever lands first, this newer
  // value is the one owed, and the older request — whose base the newer write
  // no longer matches — is the one the server refuses.
  function dashboardUnloadUnbasedNames(form, htmxSave) {
    var base = form.__ovumcyPersistedState ? form.__ovumcyPersistedState.entries : [];
    var names = [];
    if (form.__ovumcyAutosaveInFlight && form.__ovumcyAutosaveInFlightState) {
      names = names.concat(changedDayFieldNames(form.__ovumcyAutosaveInFlightState.entries, base));
    }
    if (htmxSave && form.__ovumcyDayPatchSentEntries) {
      names = names.concat(changedDayFieldNames(form.__ovumcyDayPatchSentEntries, base));
    }
    return names;
  }

  function flushDashboardAutosaveOnPageHide(form) {
    var htmxSave;
    var version;
    var endpoint;
    var request;

    if (!form) {
      return;
    }
    htmxSave = form.__ovumcyDaySaveInFlight || null;
    if (form.dataset.autosaveDirty !== "true" && !htmxSave) {
      return;
    }
    if (!htmxSave && !form.__ovumcyAutosaveInFlight) {
      runDashboardAutosave(form);
      return;
    }

    version = form.__ovumcyAutosaveVersion || 0;
    // The open autosave already carries this edit, and it is a keepalive one:
    // it outlives the page on its own.
    if (form.__ovumcyAutosaveInFlight && version === (form.__ovumcyAutosaveInFlightVersion || 0)) {
      return;
    }
    // pagehide fires again after a back/forward-cache restore: send once.
    if (form.__ovumcyAutosaveUnloadFlushedVersion === version) {
      return;
    }

    // The same refusal the ordinary runner makes: a body it would not send is
    // not one to smuggle out on the unload path. The open htmx request's body
    // was accepted for sending, so it is the newest one left to keep.
    if (validateTemperatureInputs(form, false)) {
      endpoint = dashboardAutosaveEndpoint(form);
      request = {
        method: endpoint.method,
        url: endpoint.url,
        headers: dashboardRequestHeaders(form),
        body: buildDashboardAutosaveBody(form, dashboardUnloadUnbasedNames(form, htmxSave)).toString()
      };
    } else if (htmxSave) {
      request = htmxSave;
    } else {
      return;
    }

    form.__ovumcyAutosaveUnloadFlushedVersion = version;
    if (htmxSave) {
      htmxSave.resent = true;
    }
    sendKeepaliveOnPageHide(request);
  }

  // The dashboard is today's page: every day URL on it — the autosave PUT, the
  // clear and undo DELETEs, the cycle-start toggle — names the date the server
  // rendered it for. Left open across the owner's midnight, it would go on
  // writing the new day's entries into yesterday with nothing on screen saying
  // so. The local date the page opened on is noted, and once the clock has
  // moved past it the page reloads, which re-renders every one of those URLs
  // for the new day at once.
  //
  // The reload waits for anything outstanding: an edit that is dirty, on the
  // wire or refused stays on screen, is saved to the day the page shows, and
  // the reload follows that save. Typed text is never dropped for it.
  var DASHBOARD_DAY_CHECK_INTERVAL_MS = 60000;
  var dashboardOpenedOnDay = "";
  var dashboardDayReloadStarted = false;

  // The browser's own zone is the one the timezone header and cookie report,
  // so the server's "today" for this page moves when this key does. Only a
  // change is read, never a comparison with the rendered date.
  function dashboardLocalDayKey(at) {
    var now = typeof at === "number" ? new Date(at) : new Date();
    return String(now.getFullYear()) + "-" + String(now.getMonth() + 1) + "-" + String(now.getDate());
  }

  // The page's day is keyed at the moment its navigation started, before the
  // server rendered it, so a render that straddles midnight costs at most one
  // extra reload instead of a page that shows yesterday and never moves.
  function dashboardNavigationStartDayKey() {
    var elapsed = window.performance && typeof window.performance.now === "function" ? window.performance.now() : 0;
    return dashboardLocalDayKey(Date.now() - elapsed);
  }

  function dashboardHoldsOutstandingWork() {
    var forms = document.querySelectorAll("[data-dashboard-save-form]");
    for (var index = 0; index < forms.length; index++) {
      var form = forms[index];
      if (
        form.dataset.autosaveDirty === "true" ||
        form.__ovumcyAutosaveInFlight ||
        form.__ovumcyDaySaveInFlight ||
        form.__ovumcyAutosaveFailed
      ) {
        return true;
      }
    }
    // Any other request on the page (cycle start, clear today) is still
    // running while htmx keeps its request class on the element.
    return !!document.querySelector(".htmx-request");
  }

  function reloadDashboardOnNewDay() {
    if (dashboardDayReloadStarted || !dashboardOpenedOnDay) {
      return false;
    }
    if (dashboardLocalDayKey() === dashboardOpenedOnDay || dashboardHoldsOutstandingWork()) {
      return false;
    }
    dashboardDayReloadStarted = true;
    window.location.reload();
    return true;
  }

  function bindDashboardDayRollover() {
    if (dashboardOpenedOnDay) {
      return;
    }
    dashboardOpenedOnDay = dashboardNavigationStartDayKey();

    // A page in view is checked on a clock; a page coming back from the
    // background, a sleeping laptop or the back/forward cache is checked the
    // moment it is shown again.
    window.setInterval(reloadDashboardOnNewDay, DASHBOARD_DAY_CHECK_INTERVAL_MS);
    document.addEventListener("visibilitychange", function () {
      if (document.visibilityState !== "hidden") {
        reloadDashboardOnNewDay();
      }
    });
    window.addEventListener("pageshow", reloadDashboardOnNewDay);
  }

  function bindDashboardAutosaveBeforeUnload() {
    if (document.body && document.body.dataset.dashboardAutosaveBeforeUnloadBound === "1") {
      return;
    }
    if (document.body) {
      document.body.dataset.dashboardAutosaveBeforeUnloadBound = "1";
    }

    // Decides the prompt, sends nothing: the owner may yet stay.
    window.addEventListener("beforeunload", function (event) {
      var forms = document.querySelectorAll("[data-dashboard-save-form]");
      var saving = false;
      for (var index = 0; index < forms.length; index++) {
        if (forms[index].__ovumcyAutosaveInFlight || forms[index].__ovumcyDaySaveInFlight) {
          saving = true;
        }
      }
      if (saving) {
        warnBeforeLeavingDuringSave(event);
      }
    });

    window.addEventListener("pagehide", function () {
      var forms = document.querySelectorAll("[data-dashboard-save-form]");
      for (var index = 0; index < forms.length; index++) {
        flushDashboardAutosaveOnPageHide(forms[index]);
      }
    });
  }

  // The keepalive request is what keeps the edit; the browser's own leave
  // prompt is the second rail, for whatever the network does to a request
  // that has to outlive its page.
  function warnBeforeLeavingDuringSave(event) {
    if (responseReloadStarted) {
      return;
    }
    event.preventDefault();
    event.returnValue = "";
  }

  // An explicit Save goes out through htmx on an XMLHttpRequest, which the
  // browser cancels with the page. The body that request carries is noted
  // when it is sent, so the unload path can hand that same body — not
  // whatever the form holds by then — to a keepalive request that outlives
  // the page. The day upsert is a full-form, idempotent PUT: should the
  // original also land, the second write changes nothing.
  function rememberDaySaveInFlight(event) {
    var form = dayEditorFormFromEvent(event);
    var config = event && event.detail ? event.detail.requestConfig : null;
    var verb;

    if (!form || !config || config.elt !== form) {
      return;
    }
    verb = String(config.verb || "").toUpperCase();
    if (!verb || verb === "GET") {
      return;
    }
    form.__ovumcyDaySaveInFlight = {
      method: verb,
      url: String(config.path || ""),
      headers: Object.assign({}, config.headers || {}),
      body: new URLSearchParams(config.formData).toString(),
      resent: false
    };
  }

  function forgetDaySaveInFlight(event) {
    var form = dayEditorFormFromEvent(event);
    if (form) {
      form.__ovumcyDaySaveInFlight = null;
    }
  }

  // What the calendar owner expects kept is the explicit Save they pressed —
  // the noted body, never an edit typed after it and not saved.
  function resendDaySaveOnPageHide(form) {
    var pending = form.__ovumcyDaySaveInFlight;
    // pagehide fires again after a back/forward-cache restore: send once.
    if (!pending || pending.resent) {
      return;
    }
    pending.resent = true;
    sendKeepaliveOnPageHide(pending);
  }

  // Every day-save form gets exactly one unload writer. The dashboard form
  // matches the selector too (it carries hx-put), but its own pagehide flush
  // owns it — it sends the newer of the htmx body and the form — so this guard
  // only notes its htmx request and leaves the writing alone.
  function daySaveFormsOwnedByUnloadGuard() {
    var forms = document.querySelectorAll(DAY_SAVE_FORM_SELECTOR);
    var owned = [];
    for (var index = 0; index < forms.length; index++) {
      if (!isDashboardSaveForm(forms[index])) {
        owned.push(forms[index]);
      }
    }
    return owned;
  }

  // ---- The partial day write ------------------------------------------------
  //
  // A day form sends only the fields the owner changed, each beside the value
  // the edit was based on (base_<field>): what the page was rendered with, or
  // what the last accepted save left. The server keeps every field a save does
  // not name, so a change made on another device to another field survives,
  // and it refuses the save (409) only when a field the save names was changed
  // there too. The day fields are whatever the form posts: every name below is
  // the exception, never the rule.
  var DAY_PATCH_BASE_PREFIX = "base_";
  // Not day fields: they ride along on every save exactly as the form holds
  // them.
  var DAY_PATCH_PASSTHROUGH = ["csrf_token", "day_form_account", "source", "ack_period_tip"];
  // Not day fields either, but an answer: the inline cycle-start confirmation
  // goes out with the save that changed it and no other. Riding along on every
  // save, a yes given once was given again by each later edit of the day, and
  // re-marked a start the owner had since un-marked.
  var DAY_PATCH_SENT_WHEN_CHANGED = ["cycle_start"];
  // The method override names the full write a submit without this script
  // posts; the partial write carries none.
  var DAY_PATCH_DROPPED = ["_method"];
  // An unchecked checkbox posts nothing, and a field a partial write leaves
  // out keeps its stored value: turning the period off is sent as an explicit
  // false, never inferred from absence.
  var DAY_PATCH_EXPLICIT_FALSE = ["is_period"];

  function groupDayEntries(entries) {
    var grouped = { values: {}, order: [] };
    (entries || []).forEach(function (entry) {
      if (!Object.prototype.hasOwnProperty.call(grouped.values, entry[0])) {
        grouped.values[entry[0]] = [];
        grouped.order.push(entry[0]);
      }
      grouped.values[entry[0]].push(entry[1]);
    });
    return grouped;
  }

  // A checkbox group posts its members in markup order; the set is the value.
  function sameDayValues(left, right) {
    var a = (left || []).slice().sort();
    var b = (right || []).slice().sort();
    if (a.length !== b.length) {
      return false;
    }
    for (var index = 0; index < a.length; index++) {
      if (a[index] !== b[index]) {
        return false;
      }
    }
    return true;
  }

  function isDayFieldName(name) {
    return DAY_PATCH_PASSTHROUGH.indexOf(name) === -1 &&
      DAY_PATCH_SENT_WHEN_CHANGED.indexOf(name) === -1 &&
      DAY_PATCH_DROPPED.indexOf(name) === -1;
  }

  function dayFieldNamesOf(current, base) {
    var names = current.order.slice();
    base.order.forEach(function (name) {
      if (names.indexOf(name) === -1) {
        names.push(name);
      }
    });
    return names.filter(isDayFieldName);
  }

  function changedDayFieldNames(currentEntries, baseEntries) {
    var current = groupDayEntries(currentEntries);
    var base = groupDayEntries(baseEntries);
    return dayFieldNamesOf(current, base).filter(function (name) {
      return !sameDayValues(current.values[name], base.values[name]);
    });
  }

  // A field with no value left (an emptied group, a cleared radio) is still
  // named, so the write clears it instead of keeping what is stored.
  function pushDayPatchField(out, key, field, values) {
    if (values && values.length > 0) {
      values.forEach(function (value) {
        out.push([key, value]);
      });
      return;
    }
    out.push([key, DAY_PATCH_EXPLICIT_FALSE.indexOf(field) !== -1 ? "false" : ""]);
  }

  function dayPatchEntries(currentEntries, baseEntries, unbasedNames) {
    var current = groupDayEntries(currentEntries);
    var base = groupDayEntries(baseEntries);
    var changed = changedDayFieldNames(currentEntries, baseEntries);
    var out = [];

    current.order.forEach(function (name) {
      var sentWhenChanged = DAY_PATCH_SENT_WHEN_CHANGED.indexOf(name) !== -1;
      if (DAY_PATCH_PASSTHROUGH.indexOf(name) !== -1 ||
        (sentWhenChanged && !sameDayValues(current.values[name], base.values[name]))) {
        current.values[name].forEach(function (value) {
          out.push([name, value]);
        });
      }
    });
    changed.forEach(function (name) {
      pushDayPatchField(out, name, name, current.values[name]);
      if (!unbasedNames || unbasedNames.indexOf(name) === -1) {
        pushDayPatchField(out, DAY_PATCH_BASE_PREFIX + name, name, base.values[name]);
      }
    });
    return out;
  }

  // What the server is known to hold for this form: the dashboard's persisted
  // state (which its undo also reads), or the editor's own record.
  function dayFormBaseEntries(form) {
    if (isDashboardSaveForm(form)) {
      captureDashboardPersistedState(form);
      return form.__ovumcyPersistedState.entries;
    }
    if (!form.__ovumcyDayBaseEntries) {
      form.__ovumcyDayBaseEntries = dashboardFormEntries(form);
    }
    return form.__ovumcyDayBaseEntries;
  }

  function setDayFormBase(form, entries, empty) {
    if (isDashboardSaveForm(form)) {
      form.__ovumcyPersistedState = { entries: entries, empty: !!empty };
      return;
    }
    form.__ovumcyDayBaseEntries = entries;
  }

  // A day form submitted through htmx (the calendar's Save, Enter in a
  // journal field) carries hx-put; it goes out as the partial write instead.
  // The request config's formData is replaced as well as its parameters, so
  // the unload guard notes the body that was actually sent.
  function convertDaySaveToPatch(event) {
    var detail = event ? event.detail : null;
    var form = detail ? detail.elt : null;
    var sent = [];
    var formData;
    var parameters = {};
    var owner = dayEditorFormFromEvent(event);

    // Any request of the form starts with no stale verdict: the last answered
    // save's is not this one's.
    if (owner) {
      owner.__ovumcyDayPatchAnswerStale = false;
    }
    if (!form || !form.matches || !form.matches(DAY_SAVE_FORM_SELECTOR)) {
      return;
    }
    if (String(detail.verb || "").toLowerCase() !== "put" || !detail.formData || typeof detail.formData.forEach !== "function") {
      return;
    }
    detail.formData.forEach(function (value, name) {
      sent.push([name, String(value)]);
    });
    formData = new window.FormData();
    dayPatchEntries(sent, dayFormBaseEntries(form)).forEach(function (entry) {
      formData.append(entry[0], entry[1]);
      if (Object.prototype.hasOwnProperty.call(parameters, entry[0])) {
        parameters[entry[0]] = [].concat(parameters[entry[0]], entry[1]);
      } else {
        parameters[entry[0]] = entry[1];
      }
    });
    detail.verb = "patch";
    detail.formData = formData;
    detail.parameters = parameters;
    form.__ovumcyDayPatchSentEntries = sent.filter(function (entry) {
      return entry[0] !== "csrf_token";
    });
    form.__ovumcyDayPatchSentSequence = nextDaySaveSequence(form);
  }

  // An accepted save is the new base: the next edit is based on what it left —
  // unless a later save's answer (the autosave's) already became the base.
  function promoteDaySaveBase(event) {
    var form = dayEditorFormFromEvent(event);
    var detail = event ? event.detail : null;
    var previousState;
    if (!form || !form.__ovumcyDayPatchSentEntries) {
      return;
    }
    form.__ovumcyDayPatchAnswerStale = isStaleDaySaveAnswer(form, form.__ovumcyDayPatchSentSequence);
    if (detail && detail.successful && acceptDaySaveSequence(form, form.__ovumcyDayPatchSentSequence)) {
      previousState = isDashboardSaveForm(form) ? form.__ovumcyPersistedState : null;
      setDayFormBase(form, form.__ovumcyDayPatchSentEntries, false);
      refreshDashboardStatusHeaderIfMoved(previousState, form.__ovumcyPersistedState);
    }
    form.__ovumcyDayPatchSentEntries = null;
    form.__ovumcyDayPatchSentSequence = 0;
  }

  function restoreDayFormEntries(form, entries) {
    restoreDashboardFormState(form, entries);
    if (form.matches && form.matches("[data-day-editor-form]")) {
      syncDayEditorForm(form);
    }
  }

  // The owner's answer to a refused save. The day is read again as the server
  // renders it now. A field this edit did not change takes the stored value; a
  // field both sides changed takes the owner's choice; a field only this edit
  // changed stays. The stored day becomes the new base, so "keep mine"
  // re-sends against it and wins, while "take theirs" leaves only this edit's
  // other changes to send.
  function applyDaySaveConflictChoice(form, freshForm, choice) {
    var freshEntries = dashboardFormEntries(freshForm);
    var currentEntries = dashboardFormEntries(form);
    var base = groupDayEntries(dayFormBaseEntries(form));
    var current = groupDayEntries(currentEntries);
    var theirs = groupDayEntries(freshEntries);
    var merged = [];

    current.order.forEach(function (name) {
      if (!isDayFieldName(name)) {
        current.values[name].forEach(function (value) {
          merged.push([name, value]);
        });
      }
    });
    dayFieldNamesOf(current, theirs).concat(dayFieldNamesOf(base, base)).forEach(function (name, index, names) {
      var mineChanged;
      var theirsChanged;
      var picked;
      if (names.indexOf(name) !== index) {
        return;
      }
      mineChanged = !sameDayValues(current.values[name], base.values[name]);
      theirsChanged = !sameDayValues(theirs.values[name], base.values[name]);
      picked = !mineChanged || (theirsChanged && choice === "theirs") ? theirs.values[name] : current.values[name];
      (picked || []).forEach(function (value) {
        merged.push([name, value]);
      });
    });

    restoreDayFormEntries(form, merged);
    // What the server holds now outranks every answer still on its way.
    acceptDaySaveSequence(form, nextDaySaveSequence(form));
    setDayFormBase(form, freshEntries, dashboardRenderIsEmpty(freshForm));
    clearDashboardSaveNotice(form);
    return changedDayFieldNames(dashboardFormEntries(form), freshEntries).length > 0;
  }

  // The refusal of a conflict choice's read when the session is another
  // account's, or null for any other answer. The read asks as htmx does, so the
  // refusal is the status fragment, its key in data-flash-key; the JSON
  // envelope the same refusal takes without HX-Request (the header refresh's)
  // is read as well.
  function daySaveConflictAccountRefusal(body) {
    var parsed = parseServerStatusError(String(body || ""));
    if (parsed && parsed.key === OPEN_ACCOUNT_CHANGED_NOTICE_KEY) {
      return { text: String(parsed.text || "").trim() };
    }
    return dashboardRefusalIsAccountChange(body) ? { text: "" } : null;
  }

  function resolveDaySaveConflict(form, choice) {
    var url = String(form.getAttribute("data-day-conflict-refresh-url") || "").trim();
    var selector = isDashboardSaveForm(form) ? "[data-dashboard-save-form]" : "[data-day-editor-form]";
    var headers = dashboardRequestHeaders(form);

    if (!url || typeof window.fetch !== "function" || typeof window.DOMParser !== "function") {
      return Promise.resolve(false);
    }
    delete headers["Content-Type"];
    headers.Accept = "text/html";

    return window.fetch(url, {
      method: "GET",
      credentials: "same-origin",
      headers: headers
    }).then(function (response) {
      if (reloadOnRefreshHeader(response)) {
        return { text: "", refusal: null, reloading: true };
      }
      if (response.ok) {
        return response.text().then(function (text) {
          return { text: text, refusal: null };
        });
      }
      if (response.status === 409 && typeof response.text === "function") {
        return response.text().then(function (body) {
          return { text: "", refusal: daySaveConflictAccountRefusal(body) };
        });
      }
      return { text: "", refusal: null };
    }).then(function (answer) {
      var text = answer.text;
      var fresh;
      var unsaved;
      if (answer.reloading) {
        return false;
      }
      // Another account holds the session now, and the server sent none of its
      // day: no choice can be applied, and a retry would be refused too.
      if (answer.refusal) {
        noteDashboardRefreshAccountChanged(form, answer.refusal.text);
        return false;
      }
      fresh = text ? new window.DOMParser().parseFromString(text, "text/html").querySelector(selector) : null;
      // The day the page shows is the day the answer is about: a page left
      // open past midnight reads another day's form, and nothing is merged.
      if (!fresh || fresh.getAttribute("hx-put") !== form.getAttribute("hx-put")) {
        renderDaySaveUnreachable(form);
        return false;
      }
      unsaved = applyDaySaveConflictChoice(form, fresh, choice);
      if (isDashboardSaveForm(form)) {
        form.__ovumcyAutosaveUndo = null;
        if (unsaved) {
          return retryDashboardAutosave(form);
        }
        clearDashboardAutosaveTimers(form);
        delete form.dataset.autosaveDirty;
        form.__ovumcyAutosaveFailed = false;
        setDashboardAutosaveIndicator(form, "idle");
        return true;
      }
      // The calendar saves on an explicit press: keeping one's own version is
      // that press, repeated against the new base; taking theirs leaves any
      // other change in the form for the owner's own Save.
      if (choice === "mine" && unsaved) {
        retryDaySave(form);
      }
      return true;
    }).catch(function () {
      renderDaySaveUnreachable(form);
      return false;
    });
  }

  window.__ovumcyResolveDaySaveConflict = resolveDaySaveConflict;

  function bindDaySaveUnloadGuard() {
    if (!document.body || document.body.dataset.daySaveUnloadGuardBound === "1") {
      return;
    }
    document.body.dataset.daySaveUnloadGuardBound = "1";

    document.body.addEventListener("htmx:configRequest", convertDaySaveToPatch);
    document.body.addEventListener("htmx:beforeSend", rememberDaySaveInFlight);
    document.body.addEventListener("htmx:afterRequest", promoteDaySaveBase);
    document.body.addEventListener("htmx:afterRequest", forgetDaySaveInFlight);
    // Decides the prompt, sends nothing: the owner may yet stay.
    window.addEventListener("beforeunload", function (event) {
      var forms = daySaveFormsOwnedByUnloadGuard();
      for (var index = 0; index < forms.length; index++) {
        if (forms[index].__ovumcyDaySaveInFlight) {
          warnBeforeLeavingDuringSave(event);
          return;
        }
      }
    });
    window.addEventListener("pagehide", function () {
      var forms = daySaveFormsOwnedByUnloadGuard();
      for (var index = 0; index < forms.length; index++) {
        resendDaySaveOnPageHide(forms[index]);
      }
    });
  }

  function bindDashboardEditors() {
    var roots = document.querySelectorAll("[data-dashboard-editor]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      var form = root.querySelector("[data-dashboard-save-form]");
      if (root.dataset.dashboardEditorBound !== "1") {
        root.dataset.dashboardEditorBound = "1";

        root.addEventListener("change", function (event) {
          var currentForm = this.querySelector("[data-dashboard-save-form]");
          var periodToggle = event.target && event.target.matches && event.target.matches("[data-period-toggle]") ? event.target : null;
          if (periodToggle || (event.target && (event.target.name === "symptom_ids" || event.target.name === "mood"))) {
            syncPeriodToggleState(this);
          }
          if (periodToggle && periodToggle.checked) {
            maybeAcknowledgePeriodTip(this);
          }
          if (currentForm && event.target && event.target.name !== "csrf_token") {
            markDashboardAutosaveDirty(currentForm);
          }
        });

        root.addEventListener("input", function (event) {
          var currentForm = this.querySelector("[data-dashboard-save-form]");
          if (event.target && event.target.matches && event.target.matches("[data-dashboard-notes]")) {
            syncPeriodToggleState(this);
            syncNoteDisclosure(this);
          }
          if (currentForm && event.target && event.target.name !== "csrf_token") {
            markDashboardAutosaveDirty(currentForm);
          }
        });

        root.addEventListener("click", function (event) {
          var actionButton = closestFromEvent(event, "[data-quick-action]");
          var cycleStartButton = closestFromEvent(event, "[data-dashboard-cycle-start-button]");
          var undoButton = closestFromEvent(event, "[data-dashboard-autosave-undo]");
          if (undoButton && this.contains(undoButton)) {
            event.preventDefault();
            runDashboardUndo(this.querySelector("[data-dashboard-save-form]"));
            return;
          }
          if (actionButton && this.contains(actionButton)) {
            event.preventDefault();
            handleDashboardQuickAction(this, actionButton.getAttribute("data-quick-action"));
            return;
          }
          if (cycleStartButton && this.contains(cycleStartButton)) {
            maybeAcknowledgePeriodTip(cycleStartButton.form || this);
          }
        });

        if (form) {
          form.addEventListener("submit", function () {
            clearDashboardAutosaveTimers(this);
          });
        }

        // Reaching for a field is the last moment the page can move to the
        // new day before something is typed into the old one.
        root.addEventListener("focusin", function () {
          reloadDashboardOnNewDay();
        });
        // A field already focused before midnight gets no focusin: the first
        // keystroke after it is held back and the page moves instead.
        root.addEventListener("beforeinput", function (event) {
          if (reloadDashboardOnNewDay()) {
            event.preventDefault();
          }
        });
      }

      bindNoteDisclosures(root);
      bindAutosizeNoteFields(root);
      revealOnceTips(root);
      syncPeriodToggleState(root);
      syncNoteDisclosure(root);
      captureDashboardPersistedState(form);
      setDashboardAutosaveIndicator(form, "idle");
    }

    if (roots.length > 0) {
      bindDashboardDayRollover();
    }
    bindDashboardAutosaveBeforeUnload();
  }

  function syncDayEditorForm(form) {
    var periodToggle = form.querySelector("[data-period-toggle]");
    var isPeriod = !!(periodToggle && periodToggle.checked);
    syncPeriodFieldsets(form, isPeriod);
    syncNoteDisclosure(form);
  }

  function bindDayEditorForms() {
    var forms = document.querySelectorAll("[data-day-editor-form]");
    for (var index = 0; index < forms.length; index++) {
      var form = forms[index];
      if (form.dataset.dayEditorBound !== "1") {
        form.dataset.dayEditorBound = "1";

        form.addEventListener("change", function (event) {
          if (!event.target || !event.target.matches || !event.target.matches("[data-period-toggle]")) {
            return;
          }

          if (event.target.checked) {
            maybeAcknowledgePeriodTip(this);
          }
          syncDayEditorForm(this);
        });

        form.addEventListener("click", function (event) {
          var cycleStartButton = closestFromEvent(event, "[data-day-cycle-start-button]");
          if (!cycleStartButton || !this.contains(cycleStartButton)) {
            return;
          }
          maybeAcknowledgePeriodTip(cycleStartButton.form || this);
        });
      }

      bindNoteDisclosures(form);
      bindAutosizeNoteFields(form);
      revealOnceTips(form);
      syncDayEditorForm(form);
      // What the editor was rendered with is the base its first save states.
      dayFormBaseEntries(form);
    }

    bindDaySaveUnloadGuard();
  }

  function syncSettingsCycleForm(root) {
    var cycleInput = root.querySelector("[data-settings-cycle-length]");
    var periodInput = root.querySelector("[data-settings-period-length]");
    var cycleValue = root.querySelector("[data-settings-cycle-length-value]");
    var periodValue = root.querySelector("[data-settings-period-length-value]");
    var unpredictableInput = root.querySelector('input[name="unpredictable_cycle"]');
    if (!cycleInput || !periodInput) {
      return;
    }

    var cycleLength = clampInteger(cycleInput.value, 28, 15, 90);
    var periodLength = clampInteger(periodInput.value, 5, 1, 14);
    var guidance = cycleGuidanceState(cycleLength, periodLength);
    var showShortCycleWarning = guidance.cycleShort && !(unpredictableInput && unpredictableInput.checked);
    periodLength = guidance.periodLength;

    cycleInput.value = String(cycleLength);
    periodInput.value = String(periodLength);
    if (cycleValue) {
      cycleValue.textContent = String(cycleLength);
    }
    if (periodValue) {
      periodValue.textContent = String(periodLength);
    }
    syncDayCountValueText(cycleInput);
    syncDayCountValueText(periodInput);

    setNodeHidden(root.querySelector("[data-settings-cycle-message='error']"), !guidance.invalid);
    setNodeHidden(root.querySelector("[data-settings-cycle-message='warning']"), !guidance.warning);
    setNodeHidden(root.querySelector("[data-settings-cycle-message='adjusted']"), !guidance.adjusted);
    setNodeHidden(root.querySelector("[data-settings-cycle-message='period-long']"), !guidance.periodLong);
    setNodeHidden(root.querySelector("[data-settings-cycle-message='cycle-short']"), !showShortCycleWarning);
  }

  function bindSettingsCycleForms() {
    var roots = document.querySelectorAll("[data-settings-cycle-form]");
    if (!roots.length) {
      return;
    }

    bindSettingsDraftLeaveGuard();

    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      var draftForm = root.querySelector('form[data-settings-draft-form="cycle"]');
      var lastPeriodStartField = typeof window.__ovumcyGetDateFieldController === "function"
        ? window.__ovumcyGetDateFieldController(root.querySelector('[data-date-field-id="settings-last-period-start"], #settings-last-period-start'))
        : null;
      if (!draftForm) {
        continue;
      }

      if (root.dataset.settingsCycleBound !== "1") {
        root.dataset.settingsCycleBound = "1";
        draftForm.__ovumcySettingsDraftReset = function () {
          resetSettingsCycleDraft(this.closest("[data-settings-cycle-form]"));
        };

        root.addEventListener("input", function (event) {
          if (!event.target || !event.target.matches) {
            return;
          }
          if (event.target.matches("[data-settings-cycle-length], [data-settings-period-length], input[name='unpredictable_cycle']")) {
            syncSettingsCycleForm(this);
          }
          syncSettingsCycleDraftState(this);
        });

        root.addEventListener("change", function () {
          syncSettingsCycleDraftState(this);
        });

        root.addEventListener("submit", function (event) {
          var form = event.target;
          if (!form || !form.matches || !form.matches("form")) {
            return;
          }

          var cycleInput = this.querySelector("[data-settings-cycle-length]");
          var periodInput = this.querySelector("[data-settings-period-length]");
          var dateFieldController = typeof window.__ovumcyGetDateFieldController === "function"
            ? window.__ovumcyGetDateFieldController(this.querySelector('[data-date-field-id="settings-last-period-start"], #settings-last-period-start'))
            : null;
          if (dateFieldController && !dateFieldController.validate()) {
            event.preventDefault();
            dateFieldController.reportValidity();
            return;
          }

          var guidance = cycleGuidanceState(
            clampInteger(cycleInput ? cycleInput.value : 28, 28, 15, 90),
            clampInteger(periodInput ? periodInput.value : 5, 5, 1, 14)
          );
          if (guidance.invalid) {
            event.preventDefault();
            return;
          }

          setSettingsDraftTransition(form, true);
        });

        root.addEventListener("htmx:afterRequest", function (event) {
          var source = event && event.detail && event.detail.elt ? event.detail.elt : event.target;
          var form = source && source.matches && source.matches('form[data-settings-draft-form="cycle"]') ? source : null;
          var currentRoot = this;
          if (!form) {
            return;
          }

          if (event.detail && event.detail.successful) {
            commitSettingsDraftDefaults(form);
          } else {
            setSettingsDraftTransition(form, false);
          }
          window.setTimeout(function () {
            syncSettingsCycleForm(currentRoot);
            syncSettingsCycleDraftState(currentRoot);
          }, 0);
        });

        if (draftForm.querySelector("[data-settings-cycle-discard]")) {
          draftForm.querySelector("[data-settings-cycle-discard]").addEventListener("click", function () {
            resetSettingsCycleDraft(this.form.closest("[data-settings-cycle-form]"));
          });
        }
      }

      if (lastPeriodStartField) {
        lastPeriodStartField.validate();
      }
      syncSettingsCycleForm(root);
      syncSettingsCycleDraftState(root);
    }
  }

  function shouldTrackSettingsDraftControl(control) {
    var type;
    if (!control || !("name" in control)) {
      return false;
    }

    if (!String(control.name || "").trim() || String(control.name || "").trim() === "csrf_token") {
      return false;
    }
    if (control.matches && control.matches("[data-date-field-part]")) {
      return false;
    }

    type = String(control.type || "").toLowerCase();
    return type !== "submit" && type !== "button" && type !== "reset" && type !== "image" && type !== "file";
  }

  function isSettingsDraftFormDirty(form) {
    var controls;
    var control;
    var type;
    if (!form || !("elements" in form)) {
      return false;
    }

    controls = form.elements;
    for (var index = 0; index < controls.length; index++) {
      control = controls[index];
      if (!shouldTrackSettingsDraftControl(control)) {
        continue;
      }

      type = String(control.type || "").toLowerCase();
      if (type === "checkbox" || type === "radio") {
        if (!!control.checked !== !!control.defaultChecked) {
          return true;
        }
        continue;
      }

      if (String(control.value || "") !== String(control.defaultValue || "")) {
        return true;
      }
    }

    return false;
  }

  function commitSettingsDraftDefaults(form) {
    var controls;
    var control;
    var type;
    if (!form || !("elements" in form)) {
      return;
    }

    controls = form.elements;
    for (var index = 0; index < controls.length; index++) {
      control = controls[index];
      if (!shouldTrackSettingsDraftControl(control)) {
        continue;
      }

      type = String(control.type || "").toLowerCase();
      if (type === "checkbox" || type === "radio") {
        control.defaultChecked = !!control.checked;
        continue;
      }

      control.defaultValue = String(control.value || "");
    }
  }

  function syncSettingsDraftDateFields(scope) {
    var root = scope && scope.querySelectorAll ? scope : document;
    var fields = root.querySelectorAll("[data-date-field]");
    for (var index = 0; index < fields.length; index++) {
      var controller = typeof window.__ovumcyGetDateFieldController === "function"
        ? window.__ovumcyGetDateFieldController(fields[index])
        : null;
      if (controller && controller.input) {
        controller.setValue(String(controller.input.defaultValue || ""));
      }
    }
  }

  function syncSettingsDraftButton(button, enabled) {
    if (!button) {
      return;
    }

    button.disabled = !enabled;
    button.classList.toggle("btn-disabled", !enabled);
    button.setAttribute("aria-disabled", enabled ? "false" : "true");
  }

  function setSettingsDraftTransition(form, active) {
    if (!form) {
      return;
    }

    if (form.__ovumcySettingsDraftTransitionTimer) {
      window.clearTimeout(form.__ovumcySettingsDraftTransitionTimer);
      form.__ovumcySettingsDraftTransitionTimer = 0;
    }

    if (!active) {
      delete form.dataset.settingsDraftNavigating;
      return;
    }

    form.dataset.settingsDraftNavigating = "1";
    form.__ovumcySettingsDraftTransitionTimer = window.setTimeout(function () {
      delete form.dataset.settingsDraftNavigating;
      form.__ovumcySettingsDraftTransitionTimer = 0;
    }, 1500);
  }

  function dirtySettingsDraftForms() {
    var forms = document.querySelectorAll("form[data-settings-draft-form]");
    var dirty = [];
    for (var index = 0; index < forms.length; index++) {
      if (forms[index].dataset.settingsDraftDirty === "true" && forms[index].dataset.settingsDraftNavigating !== "1") {
        dirty.push(forms[index]);
      }
    }
    return dirty;
  }

  function firstDirtySettingsDraftForm() {
    var forms = dirtySettingsDraftForms();
    return forms.length ? forms[0] : null;
  }

  function confirmSettingsDraftDiscard(form, onAccept) {
    var message = String(form && form.getAttribute ? form.getAttribute("data-settings-unsaved-prompt") || "" : "");
    var acceptLabel = String(form && form.getAttribute ? form.getAttribute("data-settings-unsaved-accept") || "" : "");

    if (typeof window.__ovumcyOpenConfirm === "function") {
      window.__ovumcyOpenConfirm(message, acceptLabel).then(function (accepted) {
        if (accepted && typeof onAccept === "function") {
          onAccept();
        }
      });
      return;
    }

    if (window.confirm(message || "Leave without saving?") && typeof onAccept === "function") {
      onAccept();
    }
  }

  function shouldGuardSettingsDraftLink(link) {
    var href;
    var url;
    if (!link || !link.getAttribute) {
      return false;
    }
    if (link.getAttribute("target") === "_blank" || link.hasAttribute("download")) {
      return false;
    }

    href = String(link.getAttribute("href") || "").trim();
    if (!href || href.charAt(0) === "#") {
      return false;
    }

    try {
      url = new URL(link.href, window.location.href);
    } catch {
      return false;
    }

    if (url.origin !== window.location.origin) {
      return false;
    }
    if (url.pathname === window.location.pathname && url.search === window.location.search && url.hash) {
      return false;
    }
    return true;
  }

  function resetDirtySettingsDraftForms(forms) {
    var currentForms = forms || dirtySettingsDraftForms();
    for (var index = 0; index < currentForms.length; index++) {
      var form = currentForms[index];
      if (form && typeof form.__ovumcySettingsDraftReset === "function") {
        form.__ovumcySettingsDraftReset();
        continue;
      }
      if (form && typeof form.reset === "function") {
        form.reset();
        syncSettingsDraftDateFields(form);
        bindBinaryToggles(form);
      }
    }
  }

  // The settings draft shell prompts on the way out and sends nothing. That is
  // the opposite of what the dashboard journal does on unload
  // (`flushDashboardAutosaveBeforeUnload`), and deliberately so — the two
  // surfaces make opposite promises:
  //
  //   - The journal has no save button at all. Everything typed there is
  //     already destined for the server, so the page leaving is the last chance
  //     the newest value gets and a keepalive flush only keeps a promise the
  //     surface already made.
  //   - A settings card has a Save button that stays disabled until a control
  //     differs from what the server rendered, a Discard beside it, and a
  //     dirty/`navigating` state machine whose whole purpose is to make
  //     "nothing is written until Save" true. Sending on unload would make Save
  //     decorative.
  //
  // Three further reasons a flush would be wrong here, not merely redundant:
  //
  //   - The prompt is a question whose "yes" means discard, and its outcome is
  //     not observable to the page. A flush could not be conditioned on the
  //     answer, so it would persist exactly what the owner had just chosen to
  //     throw away.
  //   - A draft is not a partial record of a fact, the way a half-typed journal
  //     entry is; it is a configuration under edit. The cycle card's fields are
  //     read together — `cycleGuidanceState` clamps and cross-checks the two
  //     lengths, and the submit handler refuses an invalid combination and an
  //     incomplete `last_period_start`. Those three values move every ovulation
  //     and next-period surface, so a value the owner never confirmed would
  //     change a health display. The interface card previews the theme live and
  //     records it only on Save, so a flush there would store a theme that was
  //     merely being looked at.
  //   - Membership in this shell is one attribute wide. Keeping the unload path
  //     request-free means `data-settings-draft-form` never carries the power to
  //     write, so nothing destructive or credential-bearing — password change,
  //     data wipe, account deletion, webhook URL, calendar feed — can acquire
  //     auto-submission on navigation by being given the marker later.
  //
  // Pinned by `web/src/js/__tests__/settings-unsaved-leave.test.mjs`, which
  // asserts that no request leaves through any channel while the page unwinds.
  function bindSettingsDraftLeaveGuard() {
    if (document.body.dataset.settingsDraftLeaveGuardBound === "1") {
      return;
    }
    document.body.dataset.settingsDraftLeaveGuardBound = "1";

    window.addEventListener("beforeunload", function (event) {
      if (!firstDirtySettingsDraftForm()) {
        return;
      }

      // Cancelling the event is what raises the browser's own dialog; the
      // wording is the browser's and cannot be set from here. The in-app link
      // and submit interceptors below carry the localized prompt instead, so
      // this handler covers only the exits they cannot see (tab close, address
      // bar, history).
      event.preventDefault();
      event.returnValue = "";
    });

    document.addEventListener("click", function (event) {
      var dirtyForms = dirtySettingsDraftForms();
      var dirtyForm = dirtyForms.length ? dirtyForms[0] : null;
      var link;
      if (!dirtyForm) {
        return;
      }
      if (event.defaultPrevented || !isPrimaryClick(event)) {
        return;
      }

      link = closestFromEvent(event, "a[href]");
      if (!link || !shouldGuardSettingsDraftLink(link)) {
        return;
      }

      event.preventDefault();
      confirmSettingsDraftDiscard(dirtyForm, function () {
        resetDirtySettingsDraftForms(dirtyForms);
        window.location.assign(link.href);
      });
    });

    document.addEventListener("submit", function (event) {
      var dirtyForms = dirtySettingsDraftForms();
      var dirtyForm = dirtyForms.length ? dirtyForms[0] : null;
      var targetForm = event.target;
      if (!dirtyForm || !targetForm || !targetForm.matches || !targetForm.matches("form")) {
        return;
      }
      if (targetForm.matches("form[data-settings-draft-form]")) {
        // A draft form saving itself keeps its own draft; what it must not do
        // is silently discard a DIFFERENT draft form's unsaved edits (the
        // save may end in a full reload). Ask only about the other forms.
        dirtyForms = dirtyForms.filter(function (candidate) {
          return candidate !== targetForm;
        });
        if (!dirtyForms.length) {
          return;
        }
        dirtyForm = dirtyForms[0];
      }

      event.preventDefault();
      // The request must not start while the prompt is open.
      event.stopImmediatePropagation();
      confirmSettingsDraftDiscard(dirtyForm, function () {
        resetDirtySettingsDraftForms(dirtyForms);
        if (typeof targetForm.requestSubmit === "function") {
          targetForm.requestSubmit();
          return;
        }
        targetForm.submit();
      });
    }, true);
  }

  function syncSettingsCycleDraftState(root) {
    var form = root && root.querySelector ? root.querySelector('form[data-settings-draft-form="cycle"]') : null;
    var dirty = isSettingsDraftFormDirty(form);
    if (!form) {
      return;
    }

    form.dataset.settingsDraftDirty = dirty ? "true" : "false";
    syncSettingsDraftButton(form.querySelector("[data-settings-cycle-save]"), dirty);
    syncSettingsDraftButton(form.querySelector("[data-settings-cycle-discard]"), dirty);
    if (!dirty) {
      setSettingsDraftTransition(form, false);
    }
  }

  function resetSettingsCycleDraft(root) {
    var form = root && root.querySelector ? root.querySelector('form[data-settings-draft-form="cycle"]') : null;
    if (!root || !form) {
      return;
    }

    form.reset();
    syncSettingsDraftDateFields(form);
    bindBinaryToggles(root);
    bindUsageGoalWarnings(root);
    syncSettingsCycleForm(root);
    syncSettingsCycleDraftState(root);
  }

  function syncSettingsTrackingDraftForm(form) {
    var dirty = isSettingsDraftFormDirty(form);
    if (!form) {
      return;
    }

    form.dataset.settingsDraftDirty = dirty ? "true" : "false";
    syncSettingsDraftButton(form.querySelector("[data-settings-tracking-save]"), dirty);
    syncSettingsDraftButton(form.querySelector("[data-settings-tracking-discard]"), dirty);
    if (!dirty) {
      setSettingsDraftTransition(form, false);
    }
  }

  function resetSettingsTrackingDraftForm(form) {
    if (!form || typeof form.reset !== "function") {
      return;
    }

    form.reset();
    bindBinaryToggles(form);
    syncSettingsTrackingDraftForm(form);
  }

  function bindSettingsTrackingForms() {
    var forms = document.querySelectorAll('form[data-settings-draft-form="tracking"]');
    if (!forms.length) {
      return;
    }

    bindSettingsDraftLeaveGuard();

    for (var index = 0; index < forms.length; index++) {
      var form = forms[index];
      if (form.dataset.settingsTrackingBound !== "1") {
        form.dataset.settingsTrackingBound = "1";
        form.__ovumcySettingsDraftReset = function () {
          resetSettingsTrackingDraftForm(this);
        };

        form.addEventListener("input", function () {
          syncSettingsTrackingDraftForm(this);
        });

        form.addEventListener("change", function () {
          syncSettingsTrackingDraftForm(this);
        });

        form.addEventListener("submit", function () {
          setSettingsDraftTransition(this, true);
        });

        form.addEventListener("htmx:afterRequest", function (event) {
          var source = event && event.detail && event.detail.elt ? event.detail.elt : event.target;
          var currentForm = this;
          if (!source || source !== this) {
            return;
          }

          if (event.detail && event.detail.successful) {
            commitSettingsDraftDefaults(this);
          } else {
            setSettingsDraftTransition(this, false);
          }
          window.setTimeout(function () {
            bindBinaryToggles(currentForm);
            syncSettingsTrackingDraftForm(currentForm);
          }, 0);
        });

        if (form.querySelector("[data-settings-tracking-discard]")) {
          form.querySelector("[data-settings-tracking-discard]").addEventListener("click", function () {
            resetSettingsTrackingDraftForm(this.form);
          });
        }
      }

      bindBinaryToggles(form);
      syncSettingsTrackingDraftForm(form);
    }
  }

  // Settings sections collapse on a phone, and only on a phone.
  //
  // Measured at 390px: the page ran 8856 px before the copy pass and 8499 px
  // after it. The length is structural — ten cards open at once — so trimming
  // inside them cannot reach it. Collapsed, the same page is its ten headings.
  //
  // The disclosure is a native <details> rendered OPEN by the server, and this
  // module only closes them, and only while the phone query matches. Three
  // things follow from that shape, and they are the reason for it:
  //   * Without JS, and on every wider screen, the page is what it always was.
  //     Collapsing is an enhancement; it is never a gate in front of a setting.
  //   * The section index above the cards keeps working for free. A link into a
  //     closed card is opened by openDisclosuresAbove, which already walks the
  //     ancestors of a hash target for exactly this — no second mechanism, and
  //     no chance of the index quietly ceasing to navigate.
  //   * A section holding unsaved edits is never closed by this module. Which
  //     forms are dirty is read from dirtySettingsDraftForms rather than
  //     tracked again here.

  var SETTINGS_SECTION_MEDIA = "(max-width: 640px)";

  function settingsSectionDisclosures() {
    var root = document.querySelector("[data-settings-sections]");
    if (!root) {
      return [];
    }
    var found = [];
    // Direct children only: the account card holds a nested section of its own,
    // and folding that one would hide a control inside a control.
    for (var index = 0; index < root.children.length; index++) {
      var node = root.children[index];
      if (node.tagName === "DETAILS" && node.hasAttribute("data-settings-section")) {
        found.push(node);
      }
    }
    return found;
  }

  function settingsSectionHoldsDirtyForm(section) {
    var dirty = typeof dirtySettingsDraftForms === "function" ? dirtySettingsDraftForms() : [];
    for (var index = 0; index < dirty.length; index++) {
      if (section.contains(dirty[index])) {
        return true;
      }
    }
    return false;
  }

  function settingsSectionHoldsHashTarget(section) {
    var id = String(window.location.hash || "").replace(/^#/, "");
    if (!id) {
      return false;
    }
    var target = document.getElementById(id);
    return !!target && (target === section || section.contains(target));
  }

  function applySettingsSectionMode(collapse) {
    var sections = settingsSectionDisclosures();
    for (var index = 0; index < sections.length; index++) {
      var section = sections[index];
      if (!collapse) {
        section.open = true;
        continue;
      }
      if (settingsSectionHoldsDirtyForm(section) || settingsSectionHoldsHashTarget(section)) {
        section.open = true;
        continue;
      }
      section.open = false;
    }
  }

  // The summary is pointer-inert above 640px, but it stays focusable, so Enter
  // on it would still close a section on a screen meant to have none closed.
  // `toggle` does NOT bubble, so this cannot be delegated to the root and is
  // attached per node — idempotently, because the symptoms card replaces
  // itself through htmx and arrives as a different element each time.
  function bindSettingsSectionToggleGuard(section, query) {
    if (section.dataset.settingsSectionBound === "true") {
      return;
    }
    section.dataset.settingsSectionBound = "true";
    section.addEventListener("toggle", function (event) {
      if (!query.matches && !event.target.open) {
        event.target.open = true;
      }
    });
  }

  // An anchor jump into a card scrolls its top edge to the top of the viewport,
  // under the sticky header and, from 640px up, the sticky section index. The
  // cards' scroll-margin-top clears both, but the index wraps to as many rows
  // as the locale and the width need, so its height is measured here and
  // published on the stack as --settings-section-nav-height; the stylesheet's
  // two-row figure is only the default for a page without this script. A page
  // with no index has nothing to clear but the header.
  //
  // The sticky header wraps the same way (text zoom, locale), so its height is
  // measured too and published as --sticky-header-clearance: the header plus
  // the sliver the stylesheet's default carries. Both figures feed the cards'
  // scroll-margin-top and the index's sticky offset, and one observer watches
  // both elements.
  var SETTINGS_STICKY_HEADER_SLIVER_PX = 4;

  function publishSettingsStickyChrome(root, nav, header) {
    if (header && header.offsetHeight > 0) {
      root.style.setProperty(
        "--sticky-header-clearance",
        header.offsetHeight + SETTINGS_STICKY_HEADER_SLIVER_PX + "px"
      );
    }
    // A header that is absent or not laid out (yet) keeps whatever was last
    // published, or the stylesheet default.
    var height = nav ? nav.offsetHeight : 0;
    if (nav && !(height > 0)) {
      // Not laid out (yet): keep whatever was last published, or the default.
      return;
    }
    root.style.setProperty("--settings-section-nav-height", height + "px");
  }

  function bindSettingsSectionNavOffset() {
    var root = document.querySelector("[data-settings-sections]");
    if (!root) {
      return;
    }
    var nav = root.querySelector("[data-settings-section-nav]");
    var header = document.querySelector(".paper-header");
    publishSettingsStickyChrome(root, nav, header);
    // Re-entered after every htmx swap; neither the index nor the header is
    // ever swapped, so one observer per stack node is the whole binding.
    if (root.__ovumcySettingsChromeObserved || (!nav && !header)) {
      return;
    }
    root.__ovumcySettingsChromeObserved = true;
    var republish = function () {
      publishSettingsStickyChrome(root, nav, header);
    };
    if (typeof window.ResizeObserver === "function") {
      var observer = new window.ResizeObserver(republish);
      if (nav) {
        observer.observe(nav);
      }
      if (header) {
        observer.observe(header);
      }
      return;
    }
    window.addEventListener("resize", republish);
  }

  function bindSettingsSectionDisclosures() {
    var sections = settingsSectionDisclosures();
    if (!sections.length || !window.matchMedia) {
      return;
    }

    var query = window.matchMedia(SETTINGS_SECTION_MEDIA);
    for (var index = 0; index < sections.length; index++) {
      bindSettingsSectionToggleGuard(sections[index], query);
    }

    // Re-entered after every htmx swap (initCSPFriendlyComponents is the swap
    // hook), and collapsing is a LOAD-time decision: re-applying it here would
    // shut every section the owner had opened, each time a symptom is added.
    if (document.body.dataset.settingsSectionsBound === "true") {
      return;
    }
    document.body.dataset.settingsSectionsBound = "true";

    applySettingsSectionMode(query.matches);

    var onChange = function (event) {
      applySettingsSectionMode(event.matches);
    };
    if (typeof query.addEventListener === "function") {
      query.addEventListener("change", onChange);
    } else if (typeof query.addListener === "function") {
      query.addListener(onChange);
    }
  }

  // A card that replaces itself (hx-swap="outerHTML" onto its own id) takes the
  // focused control down with it: focus drops to BODY, and a swap that
  // re-sorts the card's rows can leave the row the owner just saved far out of
  // view, with its confirmation. The answer names where the owner should be
  // put back — an element carrying data-focus-after-swap — and this moves
  // focus there and scrolls its row clear of the sticky chrome. The marker is
  // the whole contract, so the egress and account cards can opt in by markup.
  //
  // Only a swap that took the owner's focus is repaired: when focus sat in the
  // swapped region and is gone afterwards, it lands on the marker, else on the
  // card's own summary, so a swap whose target vanished still leaves the
  // owner at the card rather than at the top of the document.
  var FOCUS_AFTER_SWAP_MARKER = "[data-focus-after-swap]";

  function focusAfterSwapRoot(event) {
    var node = event && event.target && event.target.nodeType === 1 ? event.target : null;
    if (node && node.isConnected) {
      return node;
    }
    var swapped = event && event.detail ? event.detail.target : null;
    return swapped && swapped.id ? document.getElementById(swapped.id) : null;
  }

  function scrollIntoViewBelowStickyChrome(node) {
    // The anchor carries the settings-section class, which is where the
    // clearance below the sticky chrome lives; nothing is computed here.
    var anchor = node.closest("[data-focus-scroll-anchor]") || node;
    if (typeof anchor.scrollIntoView === "function") {
      anchor.scrollIntoView({ block: "nearest" });
    }
  }

  // The new message arrives inside the swapped region already holding its
  // text, and a live region that arrives with its content is not announced. So
  // the text of whatever the marker is described by is spoken through ONE
  // page-level polite region that outlives every swap; the region is cleared
  // first and filled on the next tick so an identical message is announced
  // again. This is not the toast stack: a message has one feedback channel.
  function swapAnnouncer() {
    var existing = document.querySelector("[data-swap-announcer]");
    if (existing) {
      return existing;
    }
    var region = document.createElement("div");
    region.className = "sr-only";
    region.setAttribute("role", "status");
    region.setAttribute("aria-live", "polite");
    region.setAttribute("data-swap-announcer", "");
    document.body.appendChild(region);
    return region;
  }

  function announceDescription(marked) {
    var ids = String(marked.getAttribute("aria-describedby") || "").split(/\s+/);
    var parts = [];
    ids.forEach(function (id) {
      var node = id ? document.getElementById(id) : null;
      var text = node ? String(node.textContent || "").replace(/\s+/g, " ").trim() : "";
      if (text) {
        parts.push(text);
      }
    });
    if (!parts.length) {
      return;
    }
    var region = swapAnnouncer();
    region.textContent = "";
    window.setTimeout(function () {
      region.textContent = parts.join(" ");
    }, 0);
  }

  function bindFocusAfterSwap() {
    if (document.body.dataset.focusAfterSwapBound === "true") {
      return;
    }
    document.body.dataset.focusAfterSwapBound = "true";

    // Whether focus sat inside a swap target when its swap began, keyed by that
    // target. Overlapping swaps each keep their own entry; an entry is consumed
    // by its afterSwap, and dropped by afterRequest when no swap followed (a
    // beforeSwap with shouldSwap=false has no afterSwap to consume it).
    var focusInsideByTarget = new WeakMap();

    document.body.addEventListener("htmx:beforeSwap", function (event) {
      var swapped = event && event.detail ? event.detail.target : null;
      if (!swapped || typeof swapped !== "object") {
        return;
      }
      var active = document.activeElement;
      focusInsideByTarget.set(
        swapped,
        Boolean(event.detail.shouldSwap !== false && active && active !== document.body && swapped.contains(active))
      );
    });

    document.body.addEventListener("htmx:afterRequest", function (event) {
      var requested = event && event.detail ? event.detail.target : null;
      if (requested && typeof requested === "object") {
        focusInsideByTarget.delete(requested);
      }
    });

    document.body.addEventListener("htmx:afterSwap", function (event) {
      var swapped = event && event.detail ? event.detail.target : null;
      var inside = false;
      if (swapped && typeof swapped === "object") {
        inside = focusInsideByTarget.get(swapped) === true;
        focusInsideByTarget.delete(swapped);
      }
      var root = focusAfterSwapRoot(event);
      if (!root || !root.querySelector) {
        return;
      }
      var marked = root.matches && root.matches(FOCUS_AFTER_SWAP_MARKER) ? root : root.querySelector(FOCUS_AFTER_SWAP_MARKER);
      if (marked) {
        announceDescription(marked);
      }
      var focusLost = focusIsLost();
      // Focus the owner moved elsewhere while the request was in flight is
      // theirs: it moves only when it was in the swapped region or is gone.
      var moveFocus = marked ? inside || focusLost : inside && focusLost;
      if (!moveFocus) {
        return;
      }
      var destination = marked || root.querySelector("summary") || root;
      // preventScroll: the scroll below knows about the sticky chrome, the
      // browser's own focus scroll does not.
      restoreFocus(destination);
      scrollIntoViewBelowStickyChrome(destination);
    });
  }

  function readCheckedRadioValue(root, name) {
    if (!root || !root.querySelector) {
      return "";
    }

    var input = root.querySelector('input[name="' + name + '"]:checked');
    if (!input) {
      return "";
    }
    return String(input.value || "").trim();
  }

  function setRadioGroupValue(root, name, value) {
    if (!root || !root.querySelectorAll) {
      return false;
    }

    var normalized = String(value || "").trim();
    var inputs = root.querySelectorAll('input[name="' + name + '"]');
    var matched = false;
    for (var index = 0; index < inputs.length; index++) {
      var input = inputs[index];
      var selected = String(input.value || "").trim() === normalized;
      input.checked = selected;
      matched = matched || selected;
    }
    return matched;
  }

  var CYCLE_VIEW_NAMES = ["ring", "ribbon"];

  function cycleViewInput(root, view) {
    return root.querySelector('input[data-settings-cycle-view-input="' + view + '"]');
  }

  function readCycleViewSelection(root) {
    var selection = {};
    for (var index = 0; index < CYCLE_VIEW_NAMES.length; index++) {
      var input = cycleViewInput(root, CYCLE_VIEW_NAMES[index]);
      selection[CYCLE_VIEW_NAMES[index]] = Boolean(input && input.checked);
    }
    return selection;
  }

  function setCycleViewSelection(root, selection) {
    for (var index = 0; index < CYCLE_VIEW_NAMES.length; index++) {
      var input = cycleViewInput(root, CYCLE_VIEW_NAMES[index]);
      if (input) {
        input.checked = Boolean(selection[CYCLE_VIEW_NAMES[index]]);
      }
    }
  }

  // The map always keeps one view: the last checked box is disabled (a checked,
  // disabled chip already reads as inert), so the choice is not refused after
  // the fact and focus never sits on a control that silently undoes itself.
  function syncCycleViewOptions(root) {
    var selection = readCycleViewSelection(root);
    var checkedCount = (selection.ring ? 1 : 0) + (selection.ribbon ? 1 : 0);
    for (var index = 0; index < CYCLE_VIEW_NAMES.length; index++) {
      var view = CYCLE_VIEW_NAMES[index];
      var input = cycleViewInput(root, view);
      var option = root.querySelector('[data-settings-cycle-view-option="' + view + '"]');
      if (input) {
        input.disabled = selection[view] && checkedCount === 1;
      }
      if (option) {
        option.dataset.selected = selection[view] ? "true" : "false";
      }
    }
  }

  function syncSettingsInterfaceOptionSelections(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var language = readCheckedRadioValue(root, "language");
    var theme = normalizeThemePreference(readCheckedRadioValue(root, "theme"));
    var languageOptions = root.querySelectorAll("[data-settings-interface-language-option]");
    var themeOptions = root.querySelectorAll("[data-settings-interface-theme-option]");

    for (var languageIndex = 0; languageIndex < languageOptions.length; languageIndex++) {
      var languageOption = languageOptions[languageIndex];
      languageOption.dataset.selected = String(languageOption.getAttribute("data-settings-interface-language-option") || "") === language
        ? "true"
        : "false";
    }

    syncCycleViewOptions(root);

    for (var themeIndex = 0; themeIndex < themeOptions.length; themeIndex++) {
      var themeOption = themeOptions[themeIndex];
      themeOption.dataset.selected = normalizeThemePreference(themeOption.getAttribute("data-settings-interface-theme-option")) === theme
        ? "true"
        : "false";
    }
  }

  function currentSettingsInterfaceSelection(root) {
    return {
      language: readCheckedRadioValue(root, "language"),
      theme: normalizeThemePreference(readCheckedRadioValue(root, "theme")),
      ring: readCycleViewSelection(root).ring,
      ribbon: readCycleViewSelection(root).ribbon
    };
  }

  function sameSettingsInterfaceSelection(left, right) {
    if (!left || !right) {
      return false;
    }
    return left.language === right.language && left.theme === right.theme &&
      left.ring === right.ring && left.ribbon === right.ribbon;
  }

  function syncSettingsInterfaceForm(root) {
    var state = root ? root.__ovumcySettingsInterfaceState : null;
    var selection;
    var dirty;
    if (!root || !state) {
      return;
    }

    selection = currentSettingsInterfaceSelection(root);
    if (!selection.language && state.initial.language) {
      selection.language = state.initial.language;
      setRadioGroupValue(root, "language", selection.language);
    }
    if (!selection.theme && state.initial.theme) {
      selection.theme = state.initial.theme;
      setRadioGroupValue(root, "theme", selection.theme);
    }

    if (selection.theme) {
      applyTheme(selection.theme);
    }
    if (!selection.ring && !selection.ribbon) {
      // Not reachable through the UI (the last box is disabled); a script that
      // clears both gets the baseline back rather than an empty map.
      selection.ring = state.initial.ring;
      selection.ribbon = state.initial.ribbon;
      setCycleViewSelection(root, selection);
    }
    applyCycleViews(selection);

    syncSettingsInterfaceOptionSelections(root);
    dirty = !sameSettingsInterfaceSelection(selection, state.initial);
    root.dataset.settingsDraftDirty = dirty ? "true" : "false";
    // An account with no stored language can save the one already rendered;
    // that is not a draft, so neither Discard nor the leave guard react to it.
    syncSettingsDraftButton(state.saveButton, dirty || state.languageUnsaved);
    syncSettingsDraftButton(state.discardButton, dirty);
    if (!dirty) {
      setSettingsDraftTransition(root, false);
    }
  }

  function resetSettingsInterfaceForm(root) {
    var state = root ? root.__ovumcySettingsInterfaceState : null;
    if (!root || !state) {
      return;
    }

    setRadioGroupValue(root, "language", state.initial.language);
    setRadioGroupValue(root, "theme", state.initial.theme);
    setCycleViewSelection(root, state.initial);
    applyTheme(state.initial.theme);
    syncSettingsInterfaceForm(root);
  }

  // The confirmation of a language change arrives with the reloaded page, in the
  // card's live region. Focus it once so focus does not fall to BODY; a page
  // without that confirmation has no such node and nothing is focused.
  function focusSettingsInterfaceFlash() {
    var flash = document.querySelector("[data-settings-flash-focus]");
    if (!flash || flash.dataset.settingsFlashFocused === "1") {
      return;
    }
    flash.dataset.settingsFlashFocused = "1";
    if (typeof flash.focus === "function") {
      flash.focus({ preventScroll: true });
    }
  }

  function bindSettingsInterfaceForms() {
    var roots = document.querySelectorAll("[data-settings-interface-form]");
    if (!roots.length) {
      return;
    }
    focusSettingsInterfaceFlash();

    bindSettingsDraftLeaveGuard();

    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      var initialLanguage = readCheckedRadioValue(root, "language") || String(document.documentElement.getAttribute("lang") || "").trim();
      // The stored preference, not the rendered theme: an owner on "system"
      // must find the system tile selected, not whichever of light/dark the
      // system happens to be resolving to right now. With nothing stored the
      // rendered theme stays the initial selection, as before.
      var initialTheme = currentThemePreference();
      // Stored views, else the device default the stylesheet is applying.
      var initialViews = currentCycleViews();

      if (!root.__ovumcySettingsInterfaceState) {
        root.__ovumcySettingsInterfaceState = {
          initial: {
            language: initialLanguage,
            theme: initialTheme,
            ring: initialViews.ring,
            ribbon: initialViews.ribbon
          },
          saveButton: root.querySelector("[data-settings-interface-save]"),
          discardButton: root.querySelector("[data-settings-interface-discard]"),
          languageUnsaved: root.hasAttribute("data-settings-interface-language-unsaved")
        };
      } else {
        root.__ovumcySettingsInterfaceState.initial.language = initialLanguage;
        root.__ovumcySettingsInterfaceState.initial.theme = initialTheme;
        root.__ovumcySettingsInterfaceState.initial.ring = initialViews.ring;
        root.__ovumcySettingsInterfaceState.initial.ribbon = initialViews.ribbon;
        root.__ovumcySettingsInterfaceState.languageUnsaved = root.hasAttribute("data-settings-interface-language-unsaved");
      }

      setRadioGroupValue(root, "language", root.__ovumcySettingsInterfaceState.initial.language);
      setRadioGroupValue(root, "theme", root.__ovumcySettingsInterfaceState.initial.theme);
      setCycleViewSelection(root, root.__ovumcySettingsInterfaceState.initial);

      if (root.dataset.settingsInterfaceBound !== "1") {
        root.dataset.settingsInterfaceBound = "1";
        root.__ovumcySettingsDraftReset = function () {
          resetSettingsInterfaceForm(this);
        };

        root.addEventListener("change", function (event) {
          if (!event.target || !event.target.matches) {
            return;
          }
          if (event.target.matches('input[name="language"], input[name="theme"], input[data-settings-cycle-view-input]')) {
            syncSettingsInterfaceForm(this);
          }
        });

        root.addEventListener("submit", function (event) {
          var selection = currentSettingsInterfaceSelection(this);
          if (!selection.language || !selection.theme) {
            event.preventDefault();
            setSettingsDraftTransition(this, false);
            return;
          }

          writeStoredTheme(selection.theme);
          // Only a changed choice is stored: saving a language must not pin
          // the default views as if the owner had picked them.
          var savedViews = this.__ovumcySettingsInterfaceState && this.__ovumcySettingsInterfaceState.initial;
          if (!savedViews || savedViews.ring !== selection.ring || savedViews.ribbon !== selection.ribbon) {
            writeStoredCycleViews(selection);
          }
          setSettingsDraftTransition(this, true);
        });

        // An in-place save (same language) leaves the page as it is, so the
        // saved selection becomes the new baseline: the form is clean again and
        // the leave guard does not prompt for what was just saved.
        root.addEventListener("htmx:afterRequest", function (event) {
          var source = event && event.detail && event.detail.elt ? event.detail.elt : event.target;
          if (!source || source !== this) {
            return;
          }
          if (event.detail && event.detail.successful) {
            this.__ovumcySettingsInterfaceState.initial = currentSettingsInterfaceSelection(this);
            this.__ovumcySettingsInterfaceState.languageUnsaved = false;
            this.removeAttribute("data-settings-interface-language-unsaved");
            var unsavedHint = this.querySelector("[data-settings-interface-language-unsaved-hint]");
            if (unsavedHint) {
              unsavedHint.hidden = true;
            }
            syncSettingsInterfaceForm(this);
          } else {
            setSettingsDraftTransition(this, false);
          }
        });

        if (root.__ovumcySettingsInterfaceState.discardButton) {
          root.__ovumcySettingsInterfaceState.discardButton.addEventListener("click", function () {
            resetSettingsInterfaceForm(this.form);
          });
        }
      }

      syncSettingsInterfaceForm(root);
    }
  }

  function syncIconOptionButtons(root, activeIcon) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var normalized = String(activeIcon || "").trim();
    var buttons = root.querySelectorAll("[data-icon-option]");
    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      var selected = String(button.getAttribute("data-icon-option") || "") === normalized;
      button.setAttribute("aria-pressed", selected ? "true" : "false");
      button.setAttribute("data-selected", selected ? "true" : "false");
    }
  }

  function syncIconControl(root, nextValue) {
    if (!root || !root.querySelector) {
      return;
    }

    var valueInput = root.querySelector("[data-icon-value]");
    var normalized = String(nextValue || "").trim();
    if (!normalized && valueInput) {
      normalized = String(valueInput.value || "").trim();
    }
    if (!normalized) {
      normalized = "✨";
    }

    if (valueInput) {
      valueInput.value = normalized;
    }

    syncIconOptionButtons(root, normalized);
  }

  function bindIconControls() {
    var roots = document.querySelectorAll("[data-icon-control]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      if (root.dataset.iconControlBound !== "1") {
        root.dataset.iconControlBound = "1";

        root.addEventListener("click", function (event) {
          var button = closestFromEvent(event, "[data-icon-option]");
          if (!button || !this.contains(button)) {
            return;
          }

          event.preventDefault();
          syncIconControl(this, button.getAttribute("data-icon-option"));
        });
      }

      syncIconControl(root);
    }
  }

  // A month of day buttons is one Tab stop (roving tabindex): the arrow keys
  // move by a day and by a week, skipping disabled days, and stop at the
  // month's edges. Shared by /calendar and the onboarding date picker. The
  // buttons must be every day of the month in order, so seven steps along the
  // list is the same weekday a week later.
  var DAY_GRID_ARROW_STEPS = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

  function dayGridArrowStep(event) {
    if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
      return 0;
    }
    return DAY_GRID_ARROW_STEPS[event.key] || 0;
  }

  function dayGridArrowTarget(buttons, from, step) {
    var index = Array.prototype.indexOf.call(buttons, from);
    if (index < 0) {
      return null;
    }
    for (index += step; index >= 0 && index < buttons.length; index += step) {
      if (!buttons[index].disabled) {
        return buttons[index];
      }
    }
    return null;
  }

  function firstEnabledDayButton(buttons) {
    for (var index = 0; index < buttons.length; index++) {
      if (!buttons[index].disabled) {
        return buttons[index];
      }
    }
    return null;
  }

  function syncDayGridTabStop(buttons, stop) {
    for (var index = 0; index < buttons.length; index++) {
      buttons[index].setAttribute("tabindex", buttons[index] === stop ? "0" : "-1");
    }
  }

  // A day opened from the grid opens as the grid opens it, so the edit=1 a
  // dashboard link arrived with is dropped: kept, it would reopen whatever day
  // is current for editing (and bring its panel up) on every reload.
  function calendarDayHref(href, selectedDate) {
    var target = new URL(href, window.location.href);
    if (selectedDate) {
      target.searchParams.set("day", selectedDate);
    } else {
      target.searchParams.delete("day");
    }
    target.searchParams.delete("edit");
    return target.pathname + target.search + target.hash;
  }

  function syncCalendarURL(selectedDate) {
    if (!window.history || typeof window.history.replaceState !== "function") {
      return;
    }

    try {
      window.history.replaceState({}, "", calendarDayHref(window.location.href, selectedDate));
    } catch {
      // Ignore malformed URLs and keep current location unchanged.
    }
  }

  // Prev and Next keep the open day; Today, which names no month, still opens
  // today.
  function syncCalendarMonthNav(selectedDate) {
    var links = document.querySelectorAll("[data-calendar-month-nav] a[href]:not([data-calendar-today])");
    for (var index = 0; index < links.length; index++) {
      try {
        links[index].setAttribute("href", calendarDayHref(links[index].getAttribute("href"), selectedDate));
      } catch {
        // Leave a link with a malformed href as it was rendered.
      }
    }
  }

  function calendarDayButton(root, date) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) {
      return null;
    }
    var button = root.querySelector('button[data-day="' + date + '"]');
    return button && !button.disabled ? button : null;
  }

  // The month is one Tab stop: the day the arrow keys last reached, else the
  // selected day, else today, else the first open day takes tabindex 0. The
  // arrowed-to day is kept across swaps, which re-run this on every one.
  function calendarTabStop(root, buttons, selectedDate) {
    return calendarDayButton(root, String(root.dataset.calendarFocusDay || "")) ||
      calendarDayButton(root, selectedDate) ||
      root.querySelector('button[data-day][aria-current="date"]:not([disabled])') ||
      firstEnabledDayButton(buttons);
  }

  function syncCalendarSelection(root) {
    var selectedDate = String(root.getAttribute("data-selected-date") || "");
    var buttons = root.querySelectorAll("button[data-day]");
    var tabStop = calendarTabStop(root, buttons, selectedDate);

    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      var selected = button.getAttribute("data-day") === selectedDate;
      button.classList.toggle("selected", selected);
      if (!button.disabled) {
        button.setAttribute("aria-pressed", selected ? "true" : "false");
      }
    }
    syncDayGridTabStop(buttons, tabStop);
  }

  function moveCalendarFocus(root, from, step) {
    var target = dayGridArrowTarget(root.querySelectorAll("button[data-day]"), from, step);
    if (target) {
      root.dataset.calendarFocusDay = target.getAttribute("data-day");
      syncCalendarSelection(root);
      target.focus();
    }
  }

  // The sticky header covers the top of the viewport, so a panel scrolled to
  // the very top would sit under it.
  function calendarHeaderBottom() {
    var header = document.querySelector(".paper-header");
    return header ? Math.max(0, header.getBoundingClientRect().bottom) : 0;
  }

  // Below the month (the stacked phone and tablet layout) the panel is always
  // brought up: there its heading can sit on the last line of the screen, in
  // view and yet behind the tab bar, while everything it opened stays below the
  // fold. Beside the month it moves only when its heading is out of view.
  function revealDayPanel(panel, heading) {
    var grid = document.getElementById("calendar-grid-panel");
    var panelTop = panel.getBoundingClientRect().top;
    var stacked = Boolean(grid) && panelTop >= grid.getBoundingClientRect().bottom;
    var headerBottom = calendarHeaderBottom();
    var headingRect = heading.getBoundingClientRect();
    var viewportHeight = window.innerHeight || document.documentElement.clientHeight;
    var hidden = headingRect.top < headerBottom || headingRect.bottom > viewportHeight;
    if (!stacked && !hidden) {
      return;
    }
    window.scrollTo({
      top: window.scrollY + panelTop - headerBottom - 12,
      behavior: scrollIntoViewOptions("start").behavior || "auto",
    });
  }

  // A day opened from the grid, or re-opened by Edit, Cancel or Delete,
  // replaces the control that had focus. Focus goes to the panel heading so it
  // is announced and never falls to the body. The panel a ?day= URL loads on
  // its own leaves focus where the page put it; one loaded for editing is
  // still brought into view, since the owner came to type into it.
  function focusOpenedDayPanel(event) {
    var detail = event.detail || {};
    var target = detail.target || event.target;
    if (!target || target.id !== "day-editor") {
      return;
    }
    var heading = target.querySelector("[data-day-editor-heading]");
    if (!heading) {
      return;
    }
    var source = (detail.requestConfig && detail.requestConfig.elt) || detail.elt;
    if (source && source.hasAttribute && source.hasAttribute("data-day-editor-autoload")) {
      if (source.getAttribute("data-day-editor-autoload") === "edit") {
        revealDayPanel(target, heading);
      }
      return;
    }
    revealDayPanel(target, heading);
    heading.focus({ preventScroll: true });
  }

  function bindCalendarViews() {
    var roots = document.querySelectorAll("[data-calendar-view]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      if (root.dataset.calendarViewBound !== "1") {
        root.dataset.calendarViewBound = "1";

        root.addEventListener("click", function (event) {
          var button = closestFromEvent(event, "button[data-day]");
          if (!button || !this.contains(button)) {
            return;
          }

          var selectedDate = String(button.getAttribute("data-day") || "");
          this.setAttribute("data-selected-date", selectedDate);
          delete this.dataset.calendarFocusDay;
          syncCalendarSelection(this);
          syncCalendarURL(selectedDate);
          syncCalendarMonthNav(selectedDate);
        });

        root.addEventListener("keydown", function (event) {
          if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
            return;
          }
          var cell = closestFromEvent(event, "button[data-day]");
          var step = dayGridArrowStep(event);
          if (cell && this.contains(cell) && step) {
            event.preventDefault();
            moveCalendarFocus(this, cell, step);
            return;
          }
          if (event.key === "Escape" && closestFromEvent(event, "#day-editor")) {
            var selected = calendarDayButton(this, String(this.getAttribute("data-selected-date") || ""));
            if (selected) {
              event.preventDefault();
              delete this.dataset.calendarFocusDay;
              syncCalendarSelection(this);
              selected.focus();
            }
          }
        });

        root.addEventListener("htmx:afterSwap", focusOpenedDayPanel);
      }

      syncCalendarSelection(root);
    }
  }

  function normalizeOnboardingStep(rawStep) {
    return clampInteger(rawStep, 1, 1, 2);
  }

  function clearOnboardingStatus(state, stepKey) {
    var status = state.statusTargets[stepKey];
    if (status) {
      status.textContent = "";
    }
  }

  function clearAllOnboardingStatuses(state) {
    clearOnboardingStatus(state, "1");
    clearOnboardingStatus(state, "2");
  }

  function syncOnboardingURL(state) {
    if (!window.history || typeof window.history.replaceState !== "function") {
      return;
    }

    try {
      var currentURL = new URL(window.location.href);
      if (state.step > 1) {
        currentURL.searchParams.set("step", String(state.step));
      } else {
        currentURL.searchParams.delete("step");
      }
      var nextPath = currentURL.pathname + currentURL.search + currentURL.hash;
      if (nextPath !== (window.location.pathname + window.location.search + window.location.hash)) {
        window.history.replaceState({}, "", nextPath);
      }
    } catch {
      // Ignore malformed URLs and keep current location unchanged.
    }
  }

  function onboardingMonthKey(value) {
    return String(value.getFullYear()) + "-" + String(value.getMonth() + 1).padStart(2, "0");
  }

  function onboardingMonthStart(value) {
    return new Date(value.getFullYear(), value.getMonth(), 1);
  }

  function onboardingMonthOffset(value, months) {
    return new Date(value.getFullYear(), value.getMonth() + months, 1);
  }

  function onboardingMonthAllowed(state, month) {
    if (!state.minDate || !state.maxDate) {
      return false;
    }
    return month >= onboardingMonthStart(state.minDate) && month <= onboardingMonthStart(state.maxDate);
  }

  function clampOnboardingMonth(state, month) {
    if (!state.minDate || !state.maxDate) {
      return month;
    }
    if (month < onboardingMonthStart(state.minDate)) {
      return onboardingMonthStart(state.minDate);
    }
    if (month > onboardingMonthStart(state.maxDate)) {
      return onboardingMonthStart(state.maxDate);
    }
    return month;
  }

  function onboardingDateAllowed(state, value) {
    if (!value || !state.minDate || !state.maxDate) {
      return false;
    }
    return value >= state.minDate && value <= state.maxDate;
  }

  function renderOnboardingWeekdays(state) {
    if (!state.weekdaysContainer) {
      return;
    }

    state.weekdaysContainer.textContent = "";
    for (var weekday = 0; weekday < 7; weekday++) {
      // Jan 1 2023 was a Sunday, so 1 + weekday is Sunday-first; adding the
      // shift rotates the first column to Monday for a Monday-first owner.
      var sample = new Date(2023, 0, 1 + weekday + state.weekStartShift);
      var cell = document.createElement("span");
      cell.textContent = state.weekdayFormatter.format(sample);
      state.weekdaysContainer.appendChild(cell);
    }
  }

  function renderOnboardingDayOptions(state) {
    var container = state.dayOptionsContainer;
    if (!container || !state.visibleMonth) {
      return;
    }

    var active = document.activeElement;
    var focusedValue = active && container.contains(active) && active.hasAttribute("data-onboarding-day-value")
      ? active.getAttribute("data-onboarding-day-value")
      : "";

    container.textContent = "";

    var year = state.visibleMonth.getFullYear();
    var month = state.visibleMonth.getMonth();
    // Leading blanks before day 1: the day-of-week index inside the owner's week.
    var firstWeekday = (new Date(year, month, 1).getDay() + 7 - state.weekStartShift) % 7;
    var daysInMonth = new Date(year, month + 1, 0).getDate();

    for (var blank = 0; blank < firstWeekday; blank++) {
      var placeholder = document.createElement("span");
      placeholder.className = "onboarding-day-blank";
      placeholder.setAttribute("aria-hidden", "true");
      container.appendChild(placeholder);
    }

    for (var day = 1; day <= daysInMonth; day++) {
      var dayDate = new Date(year, month, day);
      var value = formatDateValue(dayDate);
      var button = document.createElement("button");

      button.type = "button";
      button.className = "onboarding-day-cell";
      button.textContent = String(day);
      button.setAttribute("data-onboarding-day-option", "true");
      button.setAttribute("data-onboarding-day-value", value);
      button.setAttribute("aria-label", state.dayNameFormatter.format(dayDate));

      if (!onboardingDateAllowed(state, dayDate)) {
        // A period cannot start in the future, and the server accepts nothing
        // older than the window it published, so both edges are inert here.
        button.disabled = true;
        button.classList.add("onboarding-day-cell-disabled");
        button.setAttribute("aria-pressed", "false");
      } else {
        button.setAttribute("aria-pressed", state.selectedDate === value ? "true" : "false");
        if (state.selectedDate === value) {
          button.classList.add("onboarding-day-cell-selected");
        }
        if (state.maxDate && value === formatDateValue(state.maxDate)) {
          button.classList.add("onboarding-day-cell-today");
        }
      }

      container.appendChild(button);
    }

    syncOnboardingDayTabStop(state, focusedValue);
  }

  function onboardingDayButton(container, value) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) {
      return null;
    }
    var button = container.querySelector('button[data-onboarding-day-value="' + value + '"]');
    return button && !button.disabled ? button : null;
  }

  // The month is one Tab stop: the day the arrow keys last reached, else the
  // selected day, else today (the latest day allowed), else the first open
  // day. A render replaces every button (a selection, a month change, every
  // htmx swap), so focus that was on a day is put back on the new stop.
  function syncOnboardingDayTabStop(state, focusedValue) {
    var container = state.dayOptionsContainer;
    var buttons = container.querySelectorAll("button[data-onboarding-day-option]");
    var stop = onboardingDayButton(container, state.focusDay || "") ||
      onboardingDayButton(container, state.selectedDate) ||
      (state.maxDate ? onboardingDayButton(container, formatDateValue(state.maxDate)) : null) ||
      firstEnabledDayButton(buttons);
    syncDayGridTabStop(buttons, stop);
    if (focusedValue && stop) {
      stop.focus();
    }
  }

  function moveOnboardingDayFocus(state, from, step) {
    var buttons = state.dayOptionsContainer.querySelectorAll("button[data-onboarding-day-option]");
    var target = dayGridArrowTarget(buttons, from, step);
    if (target) {
      state.focusDay = target.getAttribute("data-onboarding-day-value");
      syncDayGridTabStop(buttons, target);
      target.focus();
    }
  }

  function syncOnboardingMonthNav(state) {
    if (state.monthTitle && state.visibleMonth) {
      state.monthTitle.textContent = state.monthFormatter.format(state.visibleMonth);
    }
    if (state.picker && state.visibleMonth) {
      state.picker.setAttribute("data-onboarding-visible-month", onboardingMonthKey(state.visibleMonth));
    }
    if (state.previousMonthButton) {
      state.previousMonthButton.disabled = !state.visibleMonth
        || !onboardingMonthAllowed(state, onboardingMonthOffset(state.visibleMonth, -1));
    }
    if (state.nextMonthButton) {
      state.nextMonthButton.disabled = !state.visibleMonth
        || !onboardingMonthAllowed(state, onboardingMonthOffset(state.visibleMonth, 1));
    }
  }

  function syncOnboardingShortcuts(state) {
    for (var index = 0; index < state.shortcutButtons.length; index++) {
      var button = state.shortcutButtons[index];
      var shortcutDate = onboardingShortcutDate(state, button.getAttribute("data-onboarding-shortcut"));
      button.disabled = !onboardingDateAllowed(state, shortcutDate);
      button.setAttribute(
        "aria-pressed",
        shortcutDate && state.selectedDate === formatDateValue(shortcutDate) ? "true" : "false"
      );
    }
  }

  function onboardingShortcutDate(state, shortcut) {
    if (!state.maxDate) {
      return null;
    }
    if (shortcut === "today") {
      return new Date(state.maxDate);
    }
    if (shortcut === "yesterday") {
      var yesterday = new Date(state.maxDate);
      yesterday.setDate(yesterday.getDate() - 1);
      return yesterday;
    }
    return null;
  }

  function syncOnboardingSelectedReadout(state) {
    if (!state.selectedReadout) {
      return;
    }

    var selected = parseDateValue(state.selectedDate);
    if (!selected) {
      state.selectedReadout.textContent = "";
      return;
    }
    state.selectedReadout.textContent = state.selectedLabel
      ? state.selectedLabel.replace("%s", state.dayNameFormatter.format(selected))
      : state.dayNameFormatter.format(selected);
  }

  function syncOnboardingStepUI(state) {
    setNodeHidden(state.progress, false);

    for (var panelStep = 1; panelStep <= 2; panelStep++) {
      setNodeHidden(state.panels[String(panelStep)], state.step !== panelStep);
    }
    for (var kickerStep = 1; kickerStep <= 2; kickerStep++) {
      setNodeHidden(state.progressKickers[String(kickerStep)], state.step !== kickerStep);
    }
    if (state.progressBar) {
      state.progressBar.setAttribute("data-step", String(state.step));
    }
  }

  function syncOnboardingStartDate(state) {
    var selectedDate = parseDateValue(state.selectedDate);
    if (selectedDate && !onboardingDateAllowed(state, selectedDate)) {
      selectedDate = null;
    }

    state.selectedDate = selectedDate ? formatDateValue(selectedDate) : "";
    if (state.startDateInput) {
      state.startDateInput.value = state.selectedDate;
    }

    var reference = selectedDate || state.maxDate;
    if (!state.visibleMonth && reference) {
      state.visibleMonth = onboardingMonthStart(reference);
    }
    if (state.visibleMonth) {
      state.visibleMonth = clampOnboardingMonth(state, state.visibleMonth);
    }

    syncOnboardingMonthNav(state);
    syncOnboardingShortcuts(state);
    renderOnboardingDayOptions(state);
    syncOnboardingSelectedReadout(state);
  }

  function selectOnboardingDate(state, value) {
    var selected = parseDateValue(value);
    if (!onboardingDateAllowed(state, selected)) {
      return;
    }

    state.selectedDate = formatDateValue(selected);
    state.focusDay = "";
    state.visibleMonth = onboardingMonthStart(selected);
    clearOnboardingStatus(state, "1");
    syncOnboardingStartDate(state);
  }

  function moveOnboardingMonth(state, step) {
    if (!state.visibleMonth) {
      return;
    }

    var target = onboardingMonthOffset(state.visibleMonth, step);
    if (!onboardingMonthAllowed(state, target)) {
      return;
    }

    state.visibleMonth = target;
    syncOnboardingMonthNav(state);
    renderOnboardingDayOptions(state);
  }

  function validateOnboardingStartDate(state) {
    var selected = parseDateValue(state.selectedDate);
    if (!selected) {
      return state.requiredMessage;
    }
    if (!onboardingDateAllowed(state, selected)) {
      return state.outOfRangeMessage;
    }
    return "";
  }

  function syncOnboardingTimezoneFields(state) {
    if (!state || !state.timezoneFields) {
      return;
    }

    var timezone = currentClientTimezone();
    for (var index = 0; index < state.timezoneFields.length; index++) {
      state.timezoneFields[index].value = timezone;
    }
  }

  function syncOnboardingStepTwo(state) {
    var guidance;

    state.cycleLength = clampInteger(state.cycleLength, 28, 15, 90);
    state.periodLength = clampInteger(state.periodLength, 5, 1, 14);
    guidance = cycleGuidanceState(state.cycleLength, state.periodLength);
    state.periodLength = guidance.periodLength;

    if (state.cycleInput) {
      state.cycleInput.value = String(state.cycleLength);
    }
    if (state.periodInput) {
      state.periodInput.value = String(state.periodLength);
    }
    if (state.cycleValue) {
      state.cycleValue.textContent = String(state.cycleLength);
    }
    if (state.periodValue) {
      state.periodValue.textContent = String(state.periodLength);
    }
    syncDayCountValueText(state.cycleInput);
    syncDayCountValueText(state.periodInput);

    setNodeHidden(state.stepTwoMessages.error, !guidance.invalid);
    setNodeHidden(state.stepTwoMessages.warning, !guidance.warning);
    setNodeHidden(state.stepTwoMessages.adjusted, !guidance.adjusted);
    setNodeHidden(state.stepTwoMessages.periodLong, !guidance.periodLong);
    setNodeHidden(state.stepTwoMessages.cycleShort, !guidance.cycleShort);

    if (state.stepTwoSubmit) {
      state.stepTwoSubmit.disabled = guidance.invalid;
      state.stepTwoSubmit.classList.toggle("btn-disabled", guidance.invalid);
    }

    return guidance;
  }

  // Skipping the mode question answers nothing: every usage_goal radio is
  // cleared so the submit carries no value at all and the server applies the
  // neutral default. The skip control stays a submit button, so a browser
  // without this script still completes onboarding on the same default.
  function clearOnboardingUsageGoalChoice(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var choices = root.querySelectorAll("input[name='usage_goal']");
    for (var index = 0; index < choices.length; index++) {
      choices[index].checked = false;
    }
    bindUsageGoalWarnings(root);
  }

  // The server does not store that step 1 was skipped, so the step-2 form
  // carries it. The field is sent only while the last step-1 answer was the
  // skip; a date given after going back turns it off again.
  function syncOnboardingSkipField(root, skipped) {
    var field = root && root.querySelector ? root.querySelector("[data-onboarding-skip-field]") : null;
    if (field) {
      field.disabled = !skipped;
    }
  }

  function goToOnboardingStep(state, nextStep) {
    state.step = normalizeOnboardingStep(nextStep);
    clearAllOnboardingStatuses(state);
    syncOnboardingStepUI(state);
    syncOnboardingURL(state);
  }

  function bindOnboardingFlows() {
    var roots = document.querySelectorAll("[data-onboarding-flow]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      var state = root.__ovumcyOnboardingState;

      if (!state) {
        var picker = root.querySelector("[data-onboarding-picker]");
        var lang = String(root.getAttribute("data-lang") || "en") || "en";

        state = {
          root: root,
          step: normalizeOnboardingStep(root.getAttribute("data-initial-step")),
          minDate: parseDateValue(root.getAttribute("data-min-date")),
          maxDate: parseDateValue(root.getAttribute("data-max-date")),
          selectedDate: String(root.getAttribute("data-last-period-start") || ""),
          cycleLength: clampInteger(root.getAttribute("data-cycle-length"), 28, 15, 90),
          periodLength: clampInteger(root.getAttribute("data-period-length"), 5, 1, 14),
          periodExceedsCycleMessage: String(root.getAttribute("data-period-exceeds-cycle-message") || "Period length must not exceed cycle length."),
          lang: lang,
          weekStartShift: root.getAttribute("data-week-start") === "monday" ? 1 : 0,
          monthFormatter: new Intl.DateTimeFormat(lang, { month: "long", year: "numeric" }),
          weekdayFormatter: new Intl.DateTimeFormat(lang, { weekday: "short" }),
          dayNameFormatter: new Intl.DateTimeFormat(lang, { day: "numeric", month: "long", year: "numeric" }),
          visibleMonth: null,
          progress: root.querySelector("[data-onboarding-progress]"),
          progressBar: root.querySelector("[data-onboarding-progress-bar]"),
          picker: picker,
          selectedLabel: picker ? String(picker.getAttribute("data-selected-label") || "") : "",
          requiredMessage: picker ? String(picker.getAttribute("data-required-message") || "") : "",
          outOfRangeMessage: picker ? String(picker.getAttribute("data-out-of-range-message") || "") : "",
          startDateInput: root.querySelector("[data-onboarding-start-date]"),
          monthTitle: root.querySelector("[data-onboarding-month-title]"),
          previousMonthButton: root.querySelector("[data-onboarding-month-prev]"),
          nextMonthButton: root.querySelector("[data-onboarding-month-next]"),
          weekdaysContainer: root.querySelector("[data-onboarding-weekdays]"),
          dayOptionsContainer: root.querySelector("[data-onboarding-day-options]"),
          selectedReadout: root.querySelector("[data-onboarding-selected-date]"),
          shortcutButtons: root.querySelectorAll("[data-onboarding-shortcut]"),
          cycleInput: root.querySelector("[data-onboarding-cycle-length]"),
          periodInput: root.querySelector("[data-onboarding-period-length]"),
          cycleValue: root.querySelector("[data-onboarding-cycle-length-value]"),
          periodValue: root.querySelector("[data-onboarding-period-length-value]"),
          stepTwoSubmit: root.querySelector("[data-onboarding-step2-submit]"),
          panels: {
            "1": root.querySelector("[data-onboarding-panel='1']"),
            "2": root.querySelector("[data-onboarding-panel='2']")
          },
          progressKickers: {
            "1": root.querySelector("[data-onboarding-progress-kicker='1']"),
            "2": root.querySelector("[data-onboarding-progress-kicker='2']")
          },
          stepTwoMessages: {
            error: root.querySelector("[data-onboarding-step2-message='error']"),
            warning: root.querySelector("[data-onboarding-step2-message='warning']"),
            adjusted: root.querySelector("[data-onboarding-step2-message='adjusted']"),
            periodLong: root.querySelector("[data-onboarding-step2-message='period-long']"),
            cycleShort: root.querySelector("[data-onboarding-step2-message='cycle-short']")
          },
          timezoneFields: root.querySelectorAll("[data-onboarding-timezone-field]"),
          statusTargets: {
            "1": root.querySelector("#onboarding-step1-status"),
            "2": root.querySelector("#onboarding-step2-status")
          }
        };
        root.__ovumcyOnboardingState = state;
        renderOnboardingWeekdays(state);

        root.addEventListener("click", function (event) {
          var currentState = this.__ovumcyOnboardingState;

          var skipUsageGoalButton = closestFromEvent(event, "[data-onboarding-usage-goal-skip]");
          if (skipUsageGoalButton && this.contains(skipUsageGoalButton)) {
            clearOnboardingUsageGoalChoice(this);
            return;
          }

          var stepButton = closestFromEvent(event, "[data-onboarding-go-step]");
          if (stepButton && this.contains(stepButton)) {
            goToOnboardingStep(currentState, stepButton.getAttribute("data-onboarding-go-step"));
            return;
          }

          var monthButton = closestFromEvent(event, "[data-onboarding-month-prev], [data-onboarding-month-next]");
          if (monthButton && this.contains(monthButton)) {
            moveOnboardingMonth(currentState, monthButton.hasAttribute("data-onboarding-month-next") ? 1 : -1);
            return;
          }

          var shortcutButton = closestFromEvent(event, "[data-onboarding-shortcut]");
          if (shortcutButton && this.contains(shortcutButton)) {
            var shortcutDate = onboardingShortcutDate(currentState, shortcutButton.getAttribute("data-onboarding-shortcut"));
            if (shortcutDate) {
              selectOnboardingDate(currentState, formatDateValue(shortcutDate));
            }
            return;
          }

          var dayButton = closestFromEvent(event, "button[data-onboarding-day-option]");
          if (dayButton && this.contains(dayButton)) {
            selectOnboardingDate(currentState, dayButton.getAttribute("data-onboarding-day-value"));
          }
        });

        root.addEventListener("keydown", function (event) {
          var currentState = this.__ovumcyOnboardingState;
          var cell = closestFromEvent(event, "button[data-onboarding-day-option]");
          var step = dayGridArrowStep(event);
          if (cell && step && currentState.dayOptionsContainer && currentState.dayOptionsContainer.contains(cell)) {
            event.preventDefault();
            moveOnboardingDayFocus(currentState, cell, step);
          }
        });

        root.addEventListener("input", function (event) {
          var currentState = this.__ovumcyOnboardingState;
          if (!event.target || !event.target.matches) {
            return;
          }

          if (event.target.matches("[data-onboarding-cycle-length]")) {
            currentState.cycleLength = event.target.value;
            clearOnboardingStatus(currentState, "2");
            syncOnboardingStepTwo(currentState);
            return;
          }

          if (event.target.matches("[data-onboarding-period-length]")) {
            currentState.periodLength = event.target.value;
            clearOnboardingStatus(currentState, "2");
            syncOnboardingStepTwo(currentState);
          }
        });

        root.addEventListener("submit", function (event) {
          var form = event.target;
          var currentState = this.__ovumcyOnboardingState;
          var guidance;
          if (form && form.matches && form.matches("form[data-onboarding-form-step='1']")) {
            syncOnboardingTimezoneFields(currentState);
            // The skip answers step 1 without a date, so it bypasses the date
            // check; the step-2 form is told afterwards, once the server took it.
            currentState.skipStart = !!(event.submitter && event.submitter.matches && event.submitter.matches("[data-onboarding-skip-start]"));
            var startDateError = currentState.skipStart ? "" : validateOnboardingStartDate(currentState);
            if (startDateError) {
              event.preventDefault();
              clearOnboardingStatus(currentState, "1");
              if (currentState.statusTargets["1"]) {
                renderErrorStatus(currentState.statusTargets["1"], startDateError);
              }
            }
            return;
          }

          if (!form || !form.matches || !form.matches("form[data-onboarding-form-step='2']")) {
            return;
          }

          guidance = syncOnboardingStepTwo(currentState);
          syncOnboardingTimezoneFields(currentState);
          if (!guidance.invalid) {
            clearOnboardingStatus(currentState, "2");
            return;
          }

          event.preventDefault();
          if (currentState.statusTargets["2"]) {
            renderErrorStatus(currentState.statusTargets["2"], currentState.periodExceedsCycleMessage);
          }
        });

        root.addEventListener("htmx:afterRequest", function (event) {
          var source = event && event.detail && event.detail.elt ? event.detail.elt : event.target;
          var form = source && source.matches && source.matches("form[data-onboarding-form-step]") ? source : null;
          if (!form || !event.detail || !event.detail.successful) {
            return;
          }

          switch (form.getAttribute("data-onboarding-form-step")) {
            case "1":
              syncOnboardingSkipField(this, this.__ovumcyOnboardingState.skipStart === true);
              goToOnboardingStep(this.__ovumcyOnboardingState, 2);
              break;
          }
        });
      }

      syncOnboardingStepUI(state);
      syncOnboardingURL(state);
      syncOnboardingTimezoneFields(state);
      syncOnboardingStartDate(state);
      syncOnboardingStepTwo(state);
    }
  }

  function clearRecoveryStatuses(root) {
    var nodes = root.querySelectorAll("[data-recovery-status]");
    for (var index = 0; index < nodes.length; index++) {
      setNodeHidden(nodes[index], true);
    }
  }

  function showRecoveryStatus(root, statusKey) {
    var nodes = root.querySelectorAll("[data-recovery-status]");
    for (var index = 0; index < nodes.length; index++) {
      var node = nodes[index];
      setNodeHidden(node, node.getAttribute("data-recovery-status") !== statusKey);
    }

    if (root.__ovumcyRecoveryTimer) {
      window.clearTimeout(root.__ovumcyRecoveryTimer);
    }
    root.__ovumcyRecoveryTimer = window.setTimeout(function () {
      clearRecoveryStatuses(root);
      root.__ovumcyRecoveryTimer = 0;
    }, STATUS_CLEAR_MS);
  }

  function recoveryMessage(root, key, fallback) {
    var dataset = root && root.dataset ? root.dataset : {};
    return String(dataset[key] || fallback || "");
  }

  function notifyRecovery(root, key, fallback, kind) {
    var message = recoveryMessage(root, key, fallback);
    if (message && typeof window.showToast === "function") {
      window.showToast(message, kind);
    }
  }

  function downloadRecoveryCode(root) {
    var code = getRecoveryCodeText({
      code: root.querySelector("[data-recovery-code-value]")
    });
    if (!code) {
      return;
    }

    try {
      var content = recoveryMessage(root, "fileTitle", "Ovumcy recovery code") + "\n\n" + code + "\n\n" +
        recoveryMessage(root, "fileFooter", "Store this code offline and private.");
      var blob = new Blob([content], { type: "text/plain;charset=utf-8" });
      var objectURL = URL.createObjectURL(blob);
      var link = document.createElement("a");
      link.href = objectURL;
      link.download = "ovumcy-recovery-code.txt";
      document.body.appendChild(link);
      link.click();
      link.remove();

      window.setTimeout(function () {
        URL.revokeObjectURL(objectURL);
      }, DOWNLOAD_REVOKE_MS);

      showRecoveryStatus(root, "downloaded");
      notifyRecovery(root, "downloadSuccessMessage", "Recovery code downloaded.", "ok");
    } catch {
      showRecoveryStatus(root, "download-failed");
      notifyRecovery(root, "downloadFailedMessage", "Failed to download recovery code.", "error");
    }
  }

  function bindRecoveryCodeTools() {
    var roots = document.querySelectorAll("[data-recovery-code-tools]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      if (root.dataset.recoveryCodeBound !== "1") {
        root.dataset.recoveryCodeBound = "1";

        root.addEventListener("click", function (event) {
          var actionButton = closestFromEvent(event, "[data-recovery-action]");
          var action;
          var code;
          var currentRoot = this;
          if (!actionButton || !this.contains(actionButton)) {
            return;
          }

          action = actionButton.getAttribute("data-recovery-action");
          if (action === "download") {
            downloadRecoveryCode(currentRoot);
            return;
          }
          if (action !== "copy") {
            return;
          }

          code = getRecoveryCodeText({
            code: currentRoot.querySelector("[data-recovery-code-value]")
          });
          if (!code) {
            return;
          }

          writeTextToClipboard(code).then(function () {
            showRecoveryStatus(currentRoot, "copied");
            notifyRecovery(currentRoot, "copySuccessMessage", "Recovery code copied.", "ok");
          }).catch(function () {
            showRecoveryStatus(currentRoot, "copy-failed");
            notifyRecovery(currentRoot, "copyFailedMessage", "Failed to copy recovery code.", "error");
          });
        });
      }

      clearRecoveryStatuses(root);
    }
  }

  function syncRecoveryCodeConfirmForm(form) {
    if (!form || !form.querySelector) {
      return;
    }

    var checkbox = form.querySelector("[data-recovery-code-checkbox], #recovery-code-saved");
    var submit = form.querySelector("[data-recovery-code-submit]");
    var statusTarget = form.querySelector("[data-recovery-code-status]");
    var enabled = !!(checkbox && checkbox.checked);
    if (checkbox) {
      if (enabled && typeof checkbox.setCustomValidity === "function") {
        checkbox.setCustomValidity("");
      }
      if (enabled) {
        checkbox.removeAttribute("aria-invalid");
      }
    }
    if (enabled && statusTarget && typeof clearFormStatus === "function") {
      clearFormStatus(statusTarget);
    }
    if (!submit) {
      return;
    }

    submit.setAttribute("aria-disabled", enabled ? "false" : "true");
    submit.dataset.recoveryCodeReady = enabled ? "true" : "false";
  }

  function recoveryCodeRequiredMessage(form) {
    if (!form || !form.dataset) {
      return "Check this box to continue.";
    }

    return String(form.dataset.recoveryRequiredMessage || "Check this box to continue.");
  }

  function recoveryCodeContinuePath(form) {
    if (!form || typeof form.getAttribute !== "function") {
      return "/dashboard";
    }
    switch (String(form.getAttribute("data-recovery-continue-target") || "").trim()) {
      case "onboarding":
        return "/onboarding";
      case "settings":
        return "/settings";
      default:
        return "/dashboard";
    }
  }

  // The reveal is one-time on the server: a reload or a navigation away before
  // the owner has acknowledged the code loses it (Settings can mint a new one,
  // behind the password). Until the continue form is submitted acknowledged,
  // leaving the page asks the browser for its generic confirmation.
  var recoveryCodeAcknowledged = false;

  function recoveryCodeLeaveGuard(event) {
    if (recoveryCodeAcknowledged || !document.querySelector("[data-recovery-code-confirm]")) {
      return undefined;
    }
    event.preventDefault();
    event.returnValue = "";
    return "";
  }

  function bindRecoveryCodeLeaveGuard() {
    if (document.body.dataset.recoveryLeaveGuardBound === "1") {
      return;
    }
    document.body.dataset.recoveryLeaveGuardBound = "1";
    window.addEventListener("beforeunload", recoveryCodeLeaveGuard);
  }

  function bindRecoveryCodeConfirmForms() {
    var forms = document.querySelectorAll("[data-recovery-code-confirm]");
    if (forms.length > 0) {
      bindRecoveryCodeLeaveGuard();
    }
    for (var index = 0; index < forms.length; index++) {
      var form = forms[index];
      if (form.dataset.recoveryConfirmBound !== "1") {
        form.dataset.recoveryConfirmBound = "1";
        form.addEventListener("input", function () {
          syncRecoveryCodeConfirmForm(this);
        });
        form.addEventListener("change", function () {
          syncRecoveryCodeConfirmForm(this);
        });
        form.addEventListener("click", function () {
          var currentForm = this;
          window.setTimeout(function () {
            syncRecoveryCodeConfirmForm(currentForm);
          }, 0);
        });
        form.addEventListener("submit", function (event) {
          var checkbox = this.querySelector("[data-recovery-code-checkbox], #recovery-code-saved");
          var statusTarget = this.querySelector("[data-recovery-code-status]");
          var requiredMessage = recoveryCodeRequiredMessage(this);
          if (!checkbox) {
            // Nothing to acknowledge on this form: the native submit goes on,
            // and so must the navigation it starts.
            recoveryCodeAcknowledged = true;
            syncRecoveryCodeConfirmForm(this);
            return;
          }
          if (checkbox.checked) {
            event.preventDefault();
            syncRecoveryCodeConfirmForm(this);
            recoveryCodeAcknowledged = true;
            window.location.assign(recoveryCodeContinuePath(this));
            return;
          }

          event.preventDefault();
          if (typeof checkbox.setCustomValidity === "function") {
            checkbox.setCustomValidity(requiredMessage);
          }
          checkbox.setAttribute("aria-invalid", "true");
          if (statusTarget && typeof moveFormStatusTarget === "function") {
            moveFormStatusTarget(statusTarget, checkbox);
          }
          if (statusTarget && typeof renderFormStatusError === "function") {
            renderFormStatusError(statusTarget, requiredMessage);
          }
          if (typeof checkbox.focus === "function") {
            checkbox.focus();
          }
        });
      }
      syncRecoveryCodeConfirmForm(form);
    }
  }

  // Controls marked data-nojs-only stand in for a JS feature (hx-confirm); with
  // scripting running they are dropped, since a required one would block htmx.
  function dropNoJSOnlyControls(root) {
    root.querySelectorAll("[data-nojs-only]").forEach(function (node) {
      node.remove();
    });
  }

  function initCSPFriendlyComponents() {
    dropNoJSOnlyControls(document);
    bindMobileMenu();
    bindPWAInstallOffer();
    bindPWAInstallSettingsRow();
    if (typeof window.__ovumcyBindLocalizedDateFields === "function") {
      window.__ovumcyBindLocalizedDateFields(document);
    }
    bindBinaryToggles(document);
    bindUsageGoalWarnings(document);
    bindSymptomNameCounters(document);
    bindTemperatureInputs(document);
    bindPregnancyTestFields(document);
    // Before the hash reveal: its load-time scroll reads the cards'
    // scroll-margin-top, which depends on the measured section-index height.
    bindSettingsSectionNavOffset();
    bindHashDisclosureReveals();
    bindGoalChipEscape();
    bindDashboardNotesCounters(document);
    bindSettingsCycleForms();
    bindSettingsTrackingForms();
    bindSettingsInterfaceForms();
    bindSettingsSectionDisclosures();
    bindFocusAfterSwap();
    bindIconControls();
    bindDashboardEditors();
    bindDayEditorForms();
    bindCalendarViews();
    bindOnboardingFlows();
    bindRecoveryCodeTools();
    bindRecoveryCodeConfirmForms();
    consumeFocusAfterReload();
  }

  function configureHTMXForCSP() {
    if (!window.htmx || !window.htmx.config) {
      return;
    }

    window.htmx.config.allowEval = false;
    window.htmx.config.includeIndicatorStyles = false;
    // htmx 2.0 moved DELETE parameters into the URL query string by default
    // (methodsThatUseUrlParams gained "delete"). Our handlers read request
    // bodies via Fiber BodyParser, so restore the htmx 1.x behaviour and keep
    // DELETE inputs (e.g. the delete-account / 2FA-disable password) in the body.
    window.htmx.config.methodsThatUseUrlParams = ["get"];
    // No history snapshots: htmx would otherwise copy rendered health data
    // into localStorage (historyCacheSize) and restore it on Back.
    window.htmx.config.historyEnabled = false;
    window.htmx.config.historyCacheSize = 0;
  }

  configureHTMXForCSP();
  initClientTimezone();
  initPWAInstallPrompt();

  onDocumentReady(function () {
    clearSignedOutClientState();
    initThemePreference();
    initAuthPanelTransitions();
    initPasswordToggles();
    initLoginValidation();
    initForgotPasswordValidation();
    initRegisterValidation();
    initSettingsPasswordValidation();
    initResetPasswordValidation();
    initLoginErrorFocus();
    initConfirmModal();
    initClearDataPasswordConfirmation();
    bindCycleStartConfirmForms();
    bindPeriodOffConfirm();
    initToastAPI();
    initHTMXHooks();
    initCSPFriendlyComponents();
    syncClientTimezone();

    document.body.addEventListener("htmx:afterSwap", function () {
      initCSPFriendlyComponents();
    });
  });
})();
