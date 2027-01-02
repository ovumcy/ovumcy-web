  function copyTextWithExecCommand(text) {
    return new Promise(function (resolve, reject) {
      var textarea = document.createElement("textarea");
      textarea.value = text;
      textarea.setAttribute("readonly", "readonly");
      textarea.className = "clipboard-helper";
      textarea.setAttribute("aria-hidden", "true");
      textarea.tabIndex = -1;
      var held = document.activeElement;
      var copied;
      document.body.appendChild(textarea);
      textarea.select();

      try {
        copied = document.execCommand("copy");
      } catch {
        copied = false;
      }
      document.body.removeChild(textarea);
      // Selecting the helper took the focus off the button that was pressed.
      if (held !== document.body) {
        restoreFocus(held);
      }
      if (copied) {
        resolve();
        return;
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

  // Switches a button off or on. A button that turns disabled under the focus
  // drops it to BODY, so the one that holds it stays focusable, inert and
  // announced as unavailable, and turns disabled once the focus has left.
  function setButtonOff(button, off) {
    if (!button) {
      return;
    }
    button.__ovumcyOff = off;
    button.setAttribute("aria-disabled", off ? "true" : "false");
    button.classList.toggle("btn-disabled", off);
    button.disabled = off && document.activeElement !== button;
    if (!off || button.disabled || button.__ovumcyOffBound) {
      return;
    }
    button.__ovumcyOffBound = true;
    button.addEventListener("blur", function () {
      // A window that loses the focus blurs the button and keeps its place.
      if (this.__ovumcyOff && document.activeElement !== this) {
        this.disabled = true;
      }
    });
  }

  // On the window and in the capture phase: ahead of every other listener.
  window.addEventListener("click", function (event) {
    var button = closestFromEvent(event, "button");
    if (button && button.__ovumcyOff) {
      event.preventDefault();
      event.stopImmediatePropagation();
    }
  }, true);

  // The export and restore scripts are bundles of their own.
  window.__ovumcySetButtonOff = setButtonOff;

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

  // Written as "<ms>|<value>": a value left by a reload that never came (a
  // blocked unload, a navigation elsewhere) must not fire on a later page. The
  // page that is being reloaded takes nothing: it still runs this on a swap that
  // lands before it is gone.
  function takeAfterReload(key) {
    var stored;
    if (responseReloadStarted) {
      return "";
    }
    try {
      stored = String(window.sessionStorage.getItem(key) || "");
      window.sessionStorage.removeItem(key);
    } catch {
      return "";
    }
    var split = stored.indexOf("|");
    if (split <= 0 || Date.now() - Number(stored.slice(0, split)) > FOCUS_AFTER_RELOAD_TTL_MS) {
      return "";
    }
    return stored.slice(split + 1);
  }

  // A refusal that reloads the page (a replace question gone stale) gives its
  // reason in X-Ovumcy-Notice; the reloaded page shows it. The text is the
  // server's own sentence, never anything the owner typed.
  var REFUSAL_AFTER_RELOAD_KEY = "ovumcy:refusal-after-reload";

  function rememberRefusalAfterReload(xhr) {
    var message = xhr.status >= 400
      ? decodeResponseNoticeHeader(xhr.getResponseHeader("X-Ovumcy-Notice"))
      : "";
    if (!message) {
      return;
    }
    try {
      window.sessionStorage.setItem(REFUSAL_AFTER_RELOAD_KEY, Date.now() + "|" + message);
    } catch {
      // Storage refused: the page reloads without saying why.
    }
  }

  function showRefusalAfterReload() {
    var message = takeAfterReload(REFUSAL_AFTER_RELOAD_KEY);
    if (message && typeof window.showToast === "function") {
      window.showToast(message, "error");
    }
  }

  function consumeFocusAfterReload() {
    var selector = takeAfterReload(FOCUS_AFTER_RELOAD_KEY);
    if (!selector) {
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
        document.removeEventListener(HTMX_EVENT.afterSettle, retry);
      }
    }
    document.addEventListener(HTMX_EVENT.afterSettle, retry);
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

