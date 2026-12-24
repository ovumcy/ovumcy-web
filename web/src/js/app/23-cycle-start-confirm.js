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

  // The answer to a mark, or to a goal switch, reloads the page, so what is
  // typed into the day form beside it is saved first. For a mark, only the form
  // of the marked day counts: a day panel that is not being edited has none.
  function dayFormBesideCycleStart(form) {
    var dashboardDay = form.getAttribute("data-dashboard-date");
    var dayForm;
    if (dashboardDay) {
      return document.querySelector("[data-dashboard-save-form]");
    }
    dayForm = document.querySelector("[data-day-editor-form]");
    return dayForm && dayForm.getAttribute("data-day-editor-date") === form.getAttribute("data-day-cycle-start-date")
      ? dayForm
      : null;
  }

  function daySaveRequestOpen(dayForm) {
    return dayForm.classList.contains("htmx-request");
  }

  function dayFormHoldsEdits(dayForm) {
    if (!dayForm) {
      return false;
    }
    if (daySaveRequestOpen(dayForm)) {
      return true;
    }
    if (isDashboardSaveForm(dayForm)) {
      return dayForm.dataset.autosaveDirty === "true" || !!dayForm.__ovumcyAutosaveInFlight;
    }
    return changedDayFieldNames(dashboardFormEntries(dayForm), dayFormBaseEntries(dayForm)).length > 0;
  }

  // Resolves with whether the form's htmx save lets the reload go on. An answer
  // with a notice does not: the server says such a warning once, and the
  // reload would take it off the screen unread.
  function nextDaySaveOutcome(dayForm) {
    return new Promise(function (resolve) {
      function onRequestDone(event) {
        var detail = htmxDetail(event);
        if (detail.elt !== dayForm) {
          return;
        }
        document.removeEventListener(HTMX_EVENT.requestDone, onRequestDone);
        resolve(!!detail.successful && !detail.xhr.getResponseHeader("X-Ovumcy-Notice"));
      }
      document.addEventListener(HTMX_EVENT.requestDone, onRequestDone);
    });
  }

  function saveDayEditsOnce(dayForm) {
    var outcome;
    if (daySaveRequestOpen(dayForm)) {
      return nextDaySaveOutcome(dayForm);
    }
    if (isDashboardSaveForm(dayForm)) {
      return (dayForm.__ovumcyAutosaveInFlight || runDashboardAutosave(dayForm)).then(function (saved) {
        return saved && !dayForm.__ovumcyAutosaveNoticeShown;
      });
    }
    // A form the browser or the temperature check refuses sends no request, so
    // there would be no outcome to wait for.
    if (!validateTemperatureInputs(dayForm, true) || !dayForm.reportValidity()) {
      return Promise.resolve(false);
    }
    outcome = nextDaySaveOutcome(dayForm);
    retryDaySave(dayForm);
    return outcome;
  }

  // Resolves with whether everything on screen is saved and the request whose
  // answer reloads the page may go out. Text typed while a save ran is saved by
  // the next round.
  function saveDayEditsBeforeReload(dayForm) {
    if (!dayFormHoldsEdits(dayForm)) {
      return Promise.resolve(true);
    }
    return saveDayEditsOnce(dayForm).then(function (saved) {
      if (!saved || responseReloadStarted || dashboardDayReloadStarted || !document.contains(dayForm)) {
        return false;
      }
      return saveDayEditsBeforeReload(dayForm);
    });
  }

  function bindCycleStartConfirmForms() {
    document.addEventListener("submit", function (event) {
      var form = event.target;
      var policy;
      var asks;
      var dayForm;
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
      asks = !!policy && (policy.hasConflict || policy.shortGap > 0);
      dayForm = dayFormBesideCycleStart(form);
      if (!asks && !form.__ovumcyCycleStartPending && !dayFormHoldsEdits(dayForm)) {
        return;
      }

      event.preventDefault();
      event.stopImmediatePropagation();
      // A second press while the first one asks or saves adds nothing.
      if (form.__ovumcyCycleStartPending) {
        return;
      }
      form.__ovumcyCycleStartPending = true;
      setCycleStartHiddenValue(form, "[data-cycle-start-replace-input]", false);
      setCycleStartHiddenValue(form, "[data-cycle-start-uncertain-input]", false);

      Promise.resolve()
        .then(function () {
          if (!asks || !policy.hasConflict) {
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
          if (!confirmed || !asks || policy.shortGap <= 0) {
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
          return confirmed ? saveDayEditsBeforeReload(dayForm) : false;
        })
        .then(function (ready) {
          form.__ovumcyCycleStartPending = false;
          if (ready) {
            submitCycleStartForm(form);
          }
        });
    }, true);
  }

  function bindGoalSwitchKeepsDayEdits() {
    document.addEventListener("submit", function (event) {
      var form = event.target;
      var dayForm;
      if (!form || !form.matches || !form.matches("form[data-usage-goal-quick-switch-form]")) {
        return;
      }
      if (form.dataset.dayEditsSaved === "1") {
        form.dataset.dayEditsSaved = "";
        return;
      }
      dayForm = document.querySelector("[data-dashboard-save-form]");
      if (!form.__ovumcyGoalSwitchPending && !dayFormHoldsEdits(dayForm)) {
        return;
      }
      event.preventDefault();
      event.stopImmediatePropagation();
      if (form.__ovumcyGoalSwitchPending) {
        return;
      }
      form.__ovumcyGoalSwitchPending = true;
      saveDayEditsBeforeReload(dayForm).then(function (ready) {
        form.__ovumcyGoalSwitchPending = false;
        if (ready) {
          form.dataset.dayEditsSaved = "1";
          form.requestSubmit();
        }
      });
    }, true);
  }
