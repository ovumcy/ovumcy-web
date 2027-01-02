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

  function settingsCycleGuidanceNodes(root) {
    return root.querySelectorAll("[data-settings-cycle-message]");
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
            announceGuidanceWhenSettled(this, settingsCycleGuidanceNodes(this));
          }
          syncSettingsCycleDraftState(this);
        });

        root.addEventListener("change", function () {
          syncSettingsCycleDraftState(this);
        });

        // htmx sends from its own listener on the form and ignores a cancelled
        // submit, so a date nobody can read is refused while the event is still
        // travelling down to the form. Sent, it would be an empty start, and an
        // empty start erases the stored one. A date out of range does go: the
        // server judges it by today, this page only by the day it was opened.
        root.addEventListener("submit", function (event) {
          var form = event.target;
          if (!form || !form.matches || !form.matches('form[data-settings-draft-form="cycle"]')) {
            return;
          }

          var dateFieldController = typeof window.__ovumcyGetDateFieldController === "function"
            ? window.__ovumcyGetDateFieldController(this.querySelector('[data-date-field-id="settings-last-period-start"], #settings-last-period-start'))
            : null;
          var dateState = dateFieldController && typeof dateFieldController.readState === "function"
            ? dateFieldController.readState()
            : null;
          if (!dateState || dateState.valid || dateState.reason === "out_of_range") {
            return;
          }

          dateFieldController.validate();
          stopInvalidSubmit(event);
          var status = this.querySelector("#settings-cycle-status");
          if (status) {
            renderErrorStatus(status, dateFieldController.validationMessage());
          }
          dateFieldController.focus();
        }, true);

        root.addEventListener("submit", function (event) {
          var form = event.target;
          if (form && form.matches && form.matches("form")) {
            setSettingsDraftTransition(form, true);
          }
        });

        root.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
          sendCurrentShownPeriodStart(htmxDetail(event));
        });

        root.addEventListener(HTMX_EVENT.requestDone, function (event) {
          var detail = htmxDetail(event);
          var source = detail.elt || event.target;
          var form = source && source.matches && source.matches('form[data-settings-draft-form="cycle"]') ? source : null;
          var currentRoot = this;
          if (!form || !detail.finished) {
            return;
          }

          if (settingsSaveAccepted(detail)) {
            rememberSavedPeriodStart(form, detail);
            commitSettingsDraftDefaults(form, settingsRequestBody(detail));
          }
          setSettingsDraftTransition(form, false);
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
      if (!root.__ovumcyGuidanceHeard) {
        rememberShownGuidance(root, settingsCycleGuidanceNodes(root));
      }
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

  // Whether the control holds something other than what the server rendered.
  // A hidden field reports its value as its default, so the picked symptom icon
  // is compared with the one noted when its control was bound.
  function settingsControlEdited(control) {
    var type = String(control.type || "").toLowerCase();
    if (type === "checkbox" || type === "radio") {
      return !!control.checked !== !!control.defaultChecked;
    }
    if (type === "select-one") {
      return control.selectedIndex !== renderedSelectIndex(control);
    }
    if (type === "hidden") {
      return typeof control.__ovumcyRenderedValue === "string" && control.value !== control.__ovumcyRenderedValue;
    }
    return String(control.value || "") !== String(control.defaultValue || "");
  }

  function renderedSelectIndex(select) {
    for (var index = 0; index < select.options.length; index++) {
      if (select.options[index].defaultSelected) {
        return index;
      }
    }
    return 0;
  }

  function isSettingsDraftFormDirty(form) {
    var controls;
    if (!form) {
      return false;
    }

    // The export dates are marked on their wrapper: they belong to no form.
    controls = form.elements || form.querySelectorAll("input, select, textarea");
    for (var index = 0; index < controls.length; index++) {
      if (shouldTrackSettingsDraftControl(controls[index]) && settingsControlEdited(controls[index])) {
        return true;
      }
    }

    return false;
  }

  // What the save stored is the new default: the values its request carried, not
  // the ones on screen, which may have been edited while it ran. A control the
  // request could not carry (disabled then) keeps the value it shows.
  function commitSettingsDraftDefaults(form, body) {
    Array.prototype.forEach.call(form && form.elements ? form.elements : [], function (control) {
      var sent;
      if (!shouldTrackSettingsDraftControl(control) || control.type === "hidden") {
        return;
      }
      sent = body ? body.getAll(control.name).map(String) : null;
      if (control.type === "checkbox" || control.type === "radio") {
        control.defaultChecked = sent && !control.disabled ? sent.indexOf(control.value) !== -1 : control.checked;
        return;
      }
      control.defaultValue = sent && sent.length ? sent[sent.length - 1] : String(control.value || "");
    });
  }

  // The form also sends the start it was shown with, and a saved page is not
  // re-rendered: the start that request saved is the one shown from here on.
  // Read from the request, since the field may have been edited while it ran.
  // The stored date follows only a start the request changed: an untouched one
  // was not written, and may be later than the date shown.
  function rememberSavedPeriodStart(form, detail) {
    var shown = form.querySelector('input[name="last_period_start_shown"]');
    var stored = form.querySelector('input[name="last_period_start_stored"]');
    var body = settingsRequestBody(detail);
    var saved;
    var days = form.querySelector('input[name="shown_start_days"]');
    var nextDays = detail.xhr && typeof detail.xhr.getResponseHeader === "function"
      ? detail.xhr.getResponseHeader("X-Ovumcy-Start-Days-Shown")
      : "";
    if (days && nextDays) {
      days.value = nextDays;
    }
    if (shown && body && body.has("last_period_start")) {
      saved = String(body.get("last_period_start") || "");
      if (stored && saved !== String(body.get("last_period_start_shown") || "")) {
        stored.value = saved;
      }
      shown.value = saved;
    }
  }

  // A save pressed while another is running waits with the body it was built
  // with; by the time it goes out, the first one may have saved a new start.
  function sendCurrentShownPeriodStart(detail) {
    var form = detail.elt;
    var body = settingsRequestBody(detail);
    if (!body || !form || !form.matches || !form.matches('form[data-settings-draft-form="cycle"]')) {
      return;
    }
    ["last_period_start_shown", "last_period_start_stored", "shown_start_days"].forEach(function (name) {
      var field = form.querySelector('input[name="' + name + '"]');
      if (field) {
        body.set(name, field.value);
      }
    });
  }

  // A Settings form posts what each value was rendered with (base_<name>), and
  // the server writes only what differs from it.
  function settingsBaseFields(form) {
    return form && form.querySelectorAll
      ? Array.prototype.slice.call(form.querySelectorAll('input[type="hidden"][name^="base_"]'))
      : [];
  }

  // A saved page is not re-rendered: what the accepted request sent is the base
  // from here on. An unticked box is absent from the body.
  function rememberSavedBases(form, body) {
    settingsBaseFields(form).forEach(function (field) {
      var name = field.name.slice("base_".length);
      var control = form.querySelector('[name="' + name + '"]');
      if (!control || !body) {
        return;
      }
      if (control.type === "checkbox") {
        field.value = body.has(name) ? "true" : "false";
      } else if (body.has(name)) {
        field.value = String(body.get(name));
      }
    });
  }

  document.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
    var detail = htmxDetail(event);
    var body = settingsRequestBody(detail);
    // A save that waited behind another carries the bases it was built with.
    settingsBaseFields(body ? detail.elt : null).forEach(function (field) {
      body.set(field.name, field.value);
    });
  });

  document.addEventListener(HTMX_EVENT.requestDone, function (event) {
    var detail = htmxDetail(event);
    if (detail.finished && settingsSaveAccepted(detail)) {
      rememberSavedBases(detail.elt, settingsRequestBody(detail));
    }
  });

  // The server refuses a Settings value with a 200 that carries the error text.
  function settingsSaveAccepted(detail) {
    return detail.successful && !parseServerStatusError(detail.xhr.responseText);
  }

  function settingsRequestBody(detail) {
    var request = detail.ctx && detail.ctx.request ? detail.ctx.request : null;
    var body = request ? request.body : null;
    return body && typeof body.get === "function" ? body : null;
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

  function settingsDraftSaveInFlight() {
    return Array.prototype.some.call(document.querySelectorAll("form[data-settings-draft-form]"), function (form) {
      return !!form.__ovumcySettingsSaveInFlight;
    });
  }

  function confirmSettingsDraftDiscard(form, onAccept) {
    var message = String(form && form.getAttribute ? form.getAttribute("data-settings-unsaved-prompt") || "" : "");
    var acceptLabel = String(form && form.getAttribute ? form.getAttribute("data-settings-unsaved-accept") || "" : "");
    var cancelLabel = String(form && form.getAttribute ? form.getAttribute("data-settings-unsaved-cancel") || "" : "");

    if (typeof window.__ovumcyOpenConfirm === "function") {
      window.__ovumcyOpenConfirm(message, acceptLabel, cancelLabel).then(function (accepted) {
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

  // Forms the leave question covers whose text stays in place after "Leave":
  // a sign-out can still be called off at its own confirmation.
  var LEAVE_KEPT_FORM_SELECTOR = "[data-day-editor-form], [data-dashboard-save-form], [data-settings-typed-form], [data-onboarding-flow]";

  // Settings forms with a Save of their own and no draft card around them, and
  // the export dates.
  function typedSettingsFormsWithEdits() {
    return Array.prototype.filter.call(document.querySelectorAll("[data-settings-typed-form]"), isSettingsDraftFormDirty);
  }

  // Called before the reload the server asks for (the language was switched in
  // another tab). What the owner already agreed to leave is not asked again.
  function agreeToServerReload(detail) {
    if (detail.elt) {
      (detail.elt.__ovumcyLeavesForms || []).forEach(agreeToLeaveForm);
    }
  }

  // Settings forms whose answer changes only their own part of the page. The
  // others end in a redirect or a reload, which would take the typed text along.
  var SETTINGS_IN_PLACE_FORM_SELECTOR = [
    'form[hx-target="#settings-symptoms"]',
    'form[hx-target="#settings-egress"]:not([data-settings-calendar-feed-generate]):not([data-settings-calendar-feed-rotate])',
    "form[data-settings-typed-form]",
    'form[hx-target="#settings-change-password-status"]',
    'form[data-settings-draft-form="cycle"]',
    'form[data-settings-draft-form="tracking"]',
    "form[data-import-form]"
  ].join(", ");

  function submitKeepsSettingsPage(form) {
    var language = form.matches("[data-settings-interface-form]")
      ? form.querySelector('input[name="language"]:checked')
      : null;
    return form.matches(SETTINGS_IN_PLACE_FORM_SELECTOR) || !!(language && language.defaultChecked);
  }

  // The forms a submit of `form` would take unsaved text from. The forms of the
  // day panel save the day, mark it or delete it; none of them leaves it.
  function keptFormsLeftBySubmit(form) {
    var left = [];
    if (!form.closest("#day-editor")) {
      left = left.concat(dayEditorFormsWithEdits());
    }
    if (!submitKeepsSettingsPage(form)) {
      left = left.concat(typedSettingsFormsWithEdits());
    }
    // The onboarding steps send the answers, and the language form carries them.
    if (!form.matches("[data-onboarding-form-step], [data-language-switch-form]")) {
      left = left.concat(onboardingWithUnsentAnswers());
    }
    // The dashboard's own requests save the day before they reload the page.
    if (!form.matches("[hx-post], [hx-put], [hx-patch], [hx-delete]")) {
      left = left.concat(dashboardFormsWithRefusedEdits());
    }
    return left;
  }

  function resetDirtySettingsDraftForms(forms) {
    var currentForms = forms || dirtySettingsDraftForms();
    for (var index = 0; index < currentForms.length; index++) {
      var form = currentForms[index];
      if (form && form.matches && form.matches(LEAVE_KEPT_FORM_SELECTOR)) {
        agreeToLeaveForm(form);
        continue;
      }
      if (form) {
        // The owner has just agreed to leave it: the browser does not ask again.
        form.__ovumcySettingsSaveInFlight = null;
      }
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
  //
  // The calendar's open day has a Save button too, so its links and the sign-out
  // go through the same question, and so do the dashboard once the server has
  // refused its save and the Settings forms outside the draft cards. The day
  // buttons ask in `bindCalendarDayLeaveGuard`; a close, a reload and the back
  // button in `bindDaySaveUnloadGuard`.
  function bindSettingsDraftLeaveGuard() {
    if (document.body.dataset.settingsDraftLeaveGuardBound === "1") {
      return;
    }
    document.body.dataset.settingsDraftLeaveGuardBound = "1";

    // From the request to its answer a pressed Save is not stored yet, and a
    // page that leaves cancels it. Capture: a language change reloads from a
    // bubbling before:response listener, and that reload is not asked about.
    document.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
      var detail = htmxDetail(event);
      if (detail.elt && detail.elt.matches && detail.elt.matches("form[data-settings-draft-form]")) {
        detail.elt.__ovumcySettingsSaveInFlight = detail.ctx;
      }
    });
    [HTMX_EVENT.beforeResponse, HTMX_EVENT.requestDone].forEach(function (name) {
      document.addEventListener(name, function (event) {
        var detail = htmxDetail(event);
        if (detail.elt && detail.elt.__ovumcySettingsSaveInFlight === detail.ctx) {
          detail.elt.__ovumcySettingsSaveInFlight = null;
        }
      }, true);
    });

    window.addEventListener("beforeunload", function (event) {
      if (!firstDirtySettingsDraftForm() && !settingsDraftSaveInFlight()) {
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

    window.addEventListener("beforeunload", function (event) {
      var notAgreed = function (form) {
        return !takeLeaveAgreement(form);
      };
      // A reload the server asked for drops the Settings text its request did
      // not carry, so it asks too. The onboarding steps carry what they ask for.
      if (typedSettingsFormsWithEdits().filter(notAgreed).length) {
        event.preventDefault();
        event.returnValue = "";
      }
      if (onboardingWithUnsentAnswers().filter(notAgreed).length) {
        warnBeforeLeavingDuringSave(event);
      }
    });

    // The answer is read and the reload not yet started: what this request
    // stored is no longer unsaved.
    document.addEventListener(HTMX_EVENT.responseRead, function (event) {
      var detail = htmxDetail(event);
      if (detail.xhr && detail.xhr.getResponseHeader("HX-Refresh") === "true" && settingsSaveAccepted(detail)
          && detail.elt && detail.elt.matches && detail.elt.matches("form[data-settings-typed-form]")) {
        commitSettingsDraftDefaults(detail.elt, settingsRequestBody(detail));
      }
    });

    document.addEventListener(HTMX_EVENT.requestDone, function (event) {
      var detail = htmxDetail(event);
      if (settingsSaveAccepted(detail) && detail.elt && detail.elt.matches && detail.elt.matches("form[data-settings-typed-form]")) {
        commitSettingsDraftDefaults(detail.elt, settingsRequestBody(detail));
      }
    });

    // A redirect the owner agreed to when they pressed the button.
    document.addEventListener(HTMX_EVENT.beforeResponse, function (event) {
      var detail = htmxDetail(event);
      if (detail.elt && detail.xhr && detail.xhr.getResponseHeader("HX-Redirect")) {
        (detail.elt.__ovumcyLeavesForms || []).forEach(agreeToLeaveForm);
      }
    });

    document.addEventListener("click", function (event) {
      var dirtyForms;
      var dirtyForm;
      var link;
      if (event.defaultPrevented || !isPrimaryClick(event)) {
        return;
      }

      link = closestFromEvent(event, "a[href]");
      if (!link || !shouldGuardSettingsDraftLink(link)) {
        return;
      }
      dirtyForms = dirtySettingsDraftForms().concat(
        dayEditorFormsWithEdits(),
        typedSettingsFormsWithEdits(),
        onboardingWithUnsentAnswers(),
        dashboardFormsWithRefusedEdits()
      );
      dirtyForm = dirtyForms.length ? dirtyForms[0] : null;
      if (!dirtyForm) {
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
      var targetForm = event.target;
      var confirmed;
      var keptForms;
      var dirtyForm;
      if (!targetForm || !targetForm.matches || !targetForm.matches("form")) {
        return;
      }
      if (!targetForm.matches("[hx-post], [hx-put], [hx-patch], [hx-delete]")) {
        saveDashboardEditsNow();
      }
      keptForms = keptFormsLeftBySubmit(targetForm);
      confirmed = targetForm.dataset.confirmBypass === "1" || targetForm.dataset.clearDataConfirmBypass === "1";
      if (targetForm.__ovumcyLeaveAgreed || confirmed) {
        // Asked already. A form with a confirmation of its own leaves only once
        // that one is accepted too, and an htmx one only when its answer does.
        if (confirmed || !targetForm.matches("[hx-post], [hx-put], [hx-patch], [hx-delete], [data-confirm], [data-clear-data-verify-form]")) {
          (targetForm.__ovumcyLeavesForms || []).forEach(agreeToLeaveForm);
        }
        keptForms = [];
      }
      dirtyForms = dirtyForms.concat(keptForms);
      dirtyForm = dirtyForms.length ? dirtyForms[0] : null;
      if (!dirtyForm) {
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
        resetDirtySettingsDraftForms(dirtyForms.filter(function (candidate) {
          return keptForms.indexOf(candidate) === -1;
        }));
        targetForm.__ovumcyLeavesForms = keptForms;
        if (typeof targetForm.requestSubmit === "function") {
          targetForm.__ovumcyLeaveAgreed = true;
          targetForm.requestSubmit();
          targetForm.__ovumcyLeaveAgreed = false;
          return;
        }
        keptForms.forEach(agreeToLeaveForm);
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
    rememberShownGuidance(root, settingsCycleGuidanceNodes(root));
    syncSettingsCycleDraftState(root);
    if (typeof syncRangeStepperButtons === "function") {
      syncRangeStepperButtons(form);
    }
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

        form.addEventListener(HTMX_EVENT.requestDone, function (event) {
          var detail = htmxDetail(event);
          var source = detail.elt || event.target;
          var currentForm = this;
          if (!source || source !== this || !detail.finished) {
            return;
          }

          if (settingsSaveAccepted(detail)) {
            commitSettingsDraftDefaults(this, settingsRequestBody(detail));
          }
          setSettingsDraftTransition(this, false);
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

