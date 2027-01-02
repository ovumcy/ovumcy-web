(function () {
  "use strict";

  var IMPORT_ENDPOINT = "/api/v1/imports/json";
  // The binding of the account that rendered this page. It is sent on every
  // restore, empty or not: the server refuses a restore whose binding names
  // another account, and this request (JSON, not HTMX) would otherwise read as
  // a client that renders no page and be let through without one.
  var ACCOUNT_BINDING_HEADER = "X-Ovumcy-Day-Form-Account";

  function readTextAttribute(node, name, fallback) {
    return node.getAttribute(name) || fallback;
  }

  function formatTemplate(template, values) {
    var index = 0;
    return String(template || "").replace(/%[sd]/g, function () {
      var value = index < values.length ? values[index] : "";
      index += 1;
      return String(value);
    });
  }

  function setButtonDisabled(button, disabled) {
    if (!button) {
      return;
    }
    if (typeof window.__ovumcySetButtonOff === "function") {
      window.__ovumcySetButtonOff(button, !!disabled);
      return;
    }
    button.disabled = disabled;
    button.setAttribute("aria-disabled", disabled ? "true" : "false");
  }

  function csrfToken(section) {
    var fromSection = String(section.getAttribute("data-import-csrf") || "").trim();
    if (fromSection) {
      return fromSection;
    }
    var meta = document.querySelector('meta[name="csrf-token"]');
    return meta ? String(meta.getAttribute("content") || "").trim() : "";
  }

  function readFileAsText(file) {
    return new Promise(function (resolve, reject) {
      var reader = new FileReader();
      reader.onload = function () {
        resolve(String(reader.result || ""));
      };
      reader.onerror = function () {
        reject(new Error("file_read_failed"));
      };
      reader.readAsText(file);
    });
  }

  // The stable key of a refused restore. Every API refusal answers the shared
  // envelope {error, error_detail: {key, ...}}: the structured key is read
  // first and the top-level legacy string second.
  function errorKeyFromPayload(payload) {
    if (!payload || typeof payload !== "object") {
      return "";
    }
    var detail = payload.error_detail;
    if (detail && typeof detail.key === "string" && detail.key) {
      return detail.key;
    }
    return typeof payload.error === "string" ? payload.error : "";
  }

  // Each refusal with copy of its own. request_too_large is the body-size cap
  // answering before the handler runs; it is the same condition to the person
  // as the entry-count cap, so it shares the message.
  function messageForErrorKey(context, key) {
    switch (key) {
      case "invalid import file":
        return context.invalidFileMessage;
      case "import file too large":
      case "request_too_large":
        return context.tooLargeMessage;
      case "import file records a future day":
        return context.futureDayMessage;
      case "import file names too many new symptoms":
        return context.tooManySymptomsMessage;
      case "import file exceeds the day limit":
        return context.tooManyDaysMessage;
      case "settings form account changed":
        return context.accountChangedMessage;
      default:
        return context.failedMessage;
    }
  }

  // The CSRF check refuses under a key of its own; a 403 with no key at all is a
  // proxy's page in front of the app, behind which the token may be stale all
  // the same. Every other 403 is one a fresh token cannot fix.
  function isCSRFRefusal(status, key) {
    return status === 403 && (!key || key === "csrf_refused");
  }

  // The token is re-read from /privacy, never from this page: it is public,
  // carries the csrf-token meta and sets no cookie but the CSRF one
  // (TestPrivacyPageIsASideEffectFreeCSRFTokenSource). The rules match
  // refreshCSRFToken in the app bundle, whose functions this bundle cannot reach
  // (but for window.ovumcyParseHTMLDocument).
  var CSRF_REFRESH_PAGE_URL = "/privacy";
  var CSRF_TOKEN_SHAPE = /^[A-Za-z0-9._~+/=-]{8,512}$/;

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

  async function refreshCSRFToken(context) {
    try {
      var response = await fetch(CSRF_REFRESH_PAGE_URL, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers: { Accept: "text/html" }
      });
      if (!response || !response.ok || !responseIsSameOrigin(response) || typeof response.text !== "function") {
        return;
      }
      // The app bundle's parser holds the "ovumcy" Trusted Types policy, which
      // the CSP lets exist once; without it the refresh is skipped.
      var parseHTMLDocument = window.ovumcyParseHTMLDocument;
      if (typeof parseHTMLDocument !== "function") {
        return;
      }
      var text = await response.text();
      var meta = parseHTMLDocument(text).querySelector('meta[name="csrf-token"]');
      var token = meta ? String(meta.getAttribute("content") || "").trim() : "";
      if (!CSRF_TOKEN_SHAPE.test(token)) {
        return;
      }
      context.token = token;
      context.section.setAttribute("data-import-csrf", token);
      var pageMeta = document.querySelector('meta[name="csrf-token"]');
      if (pageMeta) {
        pageMeta.setAttribute("content", token);
      }
      document.querySelectorAll('input[type="hidden"][name="csrf_token"]').forEach(function (input) {
        input.value = token;
      });
    } catch {
      // The refusal copy already says to reload if a retry is refused again.
    }
  }

  // The name is judged here because the server never receives one: the request
  // is the file's text alone. An export is ovumcy-export-<date>.json, and the
  // " (1)" a browser adds to a second copy goes before the ending.
  function hasExportExtension(file) {
    return /\.json$/i.test(String(file.name || ""));
  }

  function createImportHandler(context) {
    return async function handleImport(event) {
      event.preventDefault();

      var fileInput = context.fileInput;
      var file = fileInput && fileInput.files ? fileInput.files[0] : null;
      if (!file) {
        if (typeof window.showToast === "function") {
          window.showToast(context.emptyMessage, "error");
        }
        return;
      }
      if (!hasExportExtension(file)) {
        if (typeof window.showToast === "function") {
          window.showToast(context.wrongExtensionMessage, "error");
        }
        return;
      }

      var submitButton = context.submitButton;
      if (submitButton) {
        submitButton.classList.add("btn-loading");
        setButtonDisabled(submitButton, true);
      }

      try {
        var fileText = await readFileAsText(file);
        var headers = {
          "Content-Type": "application/json",
          Accept: "application/json",
          "X-CSRF-Token": context.token
        };
        headers[ACCOUNT_BINDING_HEADER] = context.accountBinding;
        var response = await fetch(IMPORT_ENDPOINT, {
          method: "POST",
          credentials: "same-origin",
          headers: headers,
          body: fileText
        });
        // A success without the server's mark is another program's page.
        if (response.ok && response.headers.get("X-Ovumcy-Answer") !== "1") {
          throw new Error("request_failed");
        }

        var payload = null;
        try {
          payload = await response.json();
        } catch {
          payload = null;
        }

        if (!response.ok) {
          var key = errorKeyFromPayload(payload);
          var message = messageForErrorKey(context, key);
          var csrfRefused = isCSRFRefusal(response.status, key);
          if (csrfRefused) {
            message = context.csrfRefusedMessage;
          } else if (response.status === 401) {
            message = context.unauthorizedMessage;
          }
          if (typeof window.showToast === "function") {
            window.showToast(message, "error");
          }
          if (csrfRefused) {
            await refreshCSRFToken(context);
          }
          return;
        }

        var added = payload && Number.isFinite(payload.added) ? payload.added : 0;
        var skipped = payload && Number.isFinite(payload.skipped) ? payload.skipped : 0;
        var rejected = payload && Number.isFinite(payload.rejected) ? payload.rejected : 0;
        var adjusted = payload && Number.isFinite(payload.adjusted) ? payload.adjusted : 0;

        if (typeof window.showToast === "function") {
          var successMessage = formatTemplate(context.successTemplate, [added, skipped, rejected]);
          if (adjusted > 0) {
            successMessage += " " + formatTemplate(context.adjustedTemplate, [adjusted]);
          }
          window.showToast(successMessage, "ok");
        }
        // The export card's figures on this page are older than these days.
        document.dispatchEvent(new CustomEvent("ovumcy:days-restored"));

        if (context.form && typeof context.form.reset === "function") {
          context.form.reset();
        }
      } catch {
        if (typeof window.showToast === "function") {
          window.showToast(context.failedMessage, "error");
        }
      } finally {
        if (submitButton) {
          submitButton.classList.remove("btn-loading");
          setButtonDisabled(submitButton, false);
        }
      }
    };
  }

  var section = document.querySelector("[data-import-section]");
  if (!section) {
    return;
  }

  var form = section.querySelector("[data-import-form]");
  var fileInput = section.querySelector("[data-import-file]");
  var submitButton = section.querySelector("[data-import-submit]");
  if (!form || !fileInput || !submitButton) {
    return;
  }

  var context = {
    section: section,
    form: form,
    fileInput: fileInput,
    submitButton: submitButton,
    token: csrfToken(section),
    accountBinding: String(section.getAttribute("data-import-account") || "").trim(),
    successTemplate: readTextAttribute(section, "data-import-success-template", "Restored %d days (%d already present, %d ignored)."),
    adjustedTemplate: readTextAttribute(section, "data-import-adjusted-template", "%d of them with values left out or shortened."),
    emptyMessage: readTextAttribute(section, "data-import-empty", "Choose a file to restore."),
    failedMessage: readTextAttribute(section, "data-import-failed", "Restore failed. Please try again."),
    invalidFileMessage: readTextAttribute(section, "data-import-invalid-file", "This file isn't a valid Ovumcy export."),
    wrongExtensionMessage: readTextAttribute(
      section,
      "data-import-wrong-extension",
      "Choose a JSON export from Ovumcy: its name ends in .json. If you renamed the file, change the ending back to .json."
    ),
    tooLargeMessage: readTextAttribute(section, "data-import-too-large", "That file is too large to import."),
    futureDayMessage: readTextAttribute(
      section,
      "data-import-future-day",
      "This file records a period or a pregnancy test too far ahead, so nothing was restored."
    ),
    tooManySymptomsMessage: readTextAttribute(
      section,
      "data-import-too-many-symptoms",
      "This file would take your account past 200 custom symptoms, so nothing was restored."
    ),
    tooManyDaysMessage: readTextAttribute(
      section,
      "data-import-too-many-days",
      "This file would take your account past 20,000 days, so nothing was restored."
    ),
    accountChangedMessage: readTextAttribute(
      section,
      "data-import-account-changed",
      "You're now signed in to a different account. This change was not saved. Reload the page."
    ),
    csrfRefusedMessage: readTextAttribute(
      section,
      "data-import-csrf-refused",
      "That action was refused. Please try again; if it is refused again, reload the page."
    ),
    unauthorizedMessage: readTextAttribute(section, "data-import-unauthorized", "You are not signed in. Please sign in and try again.")
  };

  form.addEventListener("submit", createImportHandler(context));
})();
