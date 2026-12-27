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
  // An answer without the header leaves that question as it is, and so does an
  // answer to a form the calendar has replaced since: the delete control on the
  // page belongs to the form rendered after it.
  // X-Ovumcy-Period-Off-Confirm-Key, its stable key, follows the question into
  // data-period-off-confirm-key.
  function applyPeriodOffConfirmHeader(form, raw, key, deleteRaw, deleteHidden) {
    var toggle = form && form.querySelector ? form.querySelector("input[data-period-toggle]") : null;
    var question;
    if (form && !form.isConnected) {
      return;
    }
    applyDeleteConfirm(form, deleteRaw ? window.__ovumcyDecodeResponseNoticeHeader(deleteRaw) : "", deleteHidden);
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

  // The delete control of the same day asks its own question
  // (X-Ovumcy-Delete-Confirm), which names the days the delete removes too and
  // the kinds of hidden data on the day (X-Ovumcy-Delete-Hidden): the control
  // sends those back as delete_hidden, so it only ever names what it asked about.
  function dayDeleteControl(root, form) {
    var date = form.getAttribute("data-day-editor-date") || form.getAttribute("data-dashboard-date") || "";
    return root.querySelector(form.hasAttribute("data-day-editor-form")
      ? '[data-day-delete-form][data-day-delete-date="' + date + '"]'
      : '[data-dashboard-clear-button][data-dashboard-date="' + date + '"]');
  }

  function setDeleteHidden(control, value) {
    var input = control.querySelector('input[name="delete_hidden"]');
    var values;
    if (input) {
      input.value = value;
    } else if (control.getAttribute("hx-vals")) {
      values = JSON.parse(control.getAttribute("hx-vals"));
      values.delete_hidden = value;
      control.setAttribute("hx-vals", JSON.stringify(values));
    }
  }

  function deleteHidden(control) {
    var input = control.querySelector('input[name="delete_hidden"]');
    return input ? input.value : JSON.parse(control.getAttribute("hx-vals") || "{}").delete_hidden || "";
  }

  // The delete control asks what the freshly read page's asks.
  function adoptDeleteConfirm(form, freshForm) {
    var fresh = dayDeleteControl(freshForm.ownerDocument, freshForm);
    if (fresh) {
      applyDeleteConfirm(form, fresh.getAttribute("hx-confirm") || "", deleteHidden(fresh));
    }
  }

  window.__ovumcyAdoptDeleteConfirm = adoptDeleteConfirm;

  function applyDeleteConfirm(form, question, hidden) {
    var control;
    if (!question || !form || !form.getAttribute) {
      return;
    }
    control = dayDeleteControl(document, form);
    if (control) {
      control.setAttribute("hx-confirm", question);
      setDeleteHidden(control, hidden || "");
    }
  }

  // shown_day is what the server knows the page was shown (X-Ovumcy-Day-Shown):
  // the day form and the delete control of the same day carry it, so a write
  // made after this page's own save is not taken for one from an outdated page.
  // An answer without it leaves what they carry.
  function applyDayShownHeader(form, stamp) {
    var date;
    var targets;
    var clear;
    var values;
    if (!form || !form.querySelector || !form.isConnected || !stamp) {
      return;
    }
    date = form.getAttribute("data-day-editor-date") || form.getAttribute("data-dashboard-date") || "";
    targets = [form.querySelector('input[name="shown_day"]')];
    if (form.hasAttribute("data-day-editor-form")) {
      targets.push(document.querySelector('[data-day-delete-form][data-day-delete-date="' + date + '"] input[name="shown_day"]'));
    }
    targets.forEach(function (input) {
      if (input) {
        input.value = stamp;
      }
    });
    clear = form.hasAttribute("data-dashboard-save-form") ? document.querySelector('[data-dashboard-clear-button][data-dashboard-date="' + date + '"]') : null;
    if (clear && clear.getAttribute("hx-vals")) {
      values = JSON.parse(clear.getAttribute("hx-vals"));
      values.shown_day = stamp;
      clear.setAttribute("hx-vals", JSON.stringify(values));
    }
  }

  window.__ovumcyApplyDayShownHeader = applyDayShownHeader;

  // A refused un-tick is not saved: the box goes back to ticked, so the next
  // un-tick asks the question the answer carried instead of passing unasked.
  function revertRefusedPeriodOff(form, stamp, question, key) {
    var toggle = form && form.querySelector ? form.querySelector("input[data-period-toggle]") : null;
    applyDayShownHeader(form, stamp);
    applyPeriodOffConfirmHeader(form, question, key);
    if (toggle && !toggle.checked) {
      toggle.checked = true;
      toggle.dispatchEvent(new Event("change", { bubbles: true }));
    }
  }

  window.__ovumcyRevertRefusedPeriodOff = revertRefusedPeriodOff;
