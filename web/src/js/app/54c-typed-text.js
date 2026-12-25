  // The symptoms and the notifications cards replace themselves with the
  // server's answer to any button inside them, and that answer knows nothing of
  // text typed into their other forms. It is carried over the swap here, in
  // memory only: a notification address must never reach the browser's storage
  // or a URL.
  var TYPED_SECTION_SELECTOR = "#settings-symptoms, #settings-egress";
  // The calendar link's choices are no typed text and ask no question on the way
  // out, but they do not reset under the owner's hand either.
  var CARRIED_FORM_SELECTOR = [
    "form[data-settings-typed-form]",
    "form[data-settings-calendar-feed-generate]",
    "form[data-settings-calendar-feed-rotate]"
  ].join(", ");
  var typedTextByTarget = new WeakMap();
  // The fingerprints of what a form was shown, kept like a base value. The
  // address one is not among them: the redrawn card names the current address.
  var SHOWN_FIELDS = ["shown_rule", "shown_webhook", "shown_feed"];

  // A form takes the server's when it was sent itself. The endpoint's own one is
  // taken after a removal from this very page, which is no change made elsewhere.
  function keptShownFields(form, sent) {
    var removed = !!sent && sent.hasAttribute("data-settings-webhook-remove");
    if (form === sent) {
      return [];
    }
    return SHOWN_FIELDS.filter(function (name) {
      return !!form.elements.namedItem(name) && !(removed && name === "shown_webhook");
    }).map(function (name) {
      return { name: name, value: form.elements.namedItem(name).value };
    });
  }

  function typedFormKey(form) {
    return ["hx-post", "hx-patch"].map(function (name) {
      return form.getAttribute(name) || "";
    }).join(" ");
  }

  function typedFormAccount(form) {
    var field = form.querySelector('input[name="day_form_account"]');
    return field ? field.value : "";
  }

  // The destination a reminder form's send_label warning named when it was drawn.
  function shownAddress(form) {
    var field = form.elements.namedItem("shown_webhook_address");
    return field ? field.value : "";
  }

  function controlDiffersFromSent(control, body) {
    if (control.type === "checkbox") {
      return control.checked !== body.has(control.name);
    }
    return control.value !== String(body.get(control.name) || "");
  }

  function noteTypedSectionText(event) {
    var detail = htmxDetail(event);
    var target = detail.requestTarget;
    var body = settingsRequestBody(detail);
    var noted = [];
    if (!target || !detail.shouldSwap || !target.matches(TYPED_SECTION_SELECTOR)) {
      return;
    }
    Array.prototype.forEach.call(target.querySelectorAll(CARRIED_FORM_SELECTOR), function (form) {
      Array.prototype.forEach.call(form.elements, function (control) {
        if (!shouldTrackSettingsDraftControl(control) || !settingsControlEdited(control)) {
          return;
        }
        var base = form.elements.namedItem("base_" + control.name);
        noted.push({
          // A form that was not sent keeps the base its text was typed against,
          // so a value changed since is still refused when it is saved. The
          // answer's own form takes the base the server drew.
          base: base && form !== detail.elt ? base.value : null,
          shown: keptShownFields(form, detail.elt),
          form: typedFormKey(form),
          account: typedFormAccount(form),
          name: control.name,
          value: control.value,
          checked: control.checked,
          address: shownAddress(form),
          // The answer has taken what its own form sent, unless it refused it.
          answered: form === detail.elt && !(body && controlDiffersFromSent(control, body)),
          focused: control === document.activeElement
        });
      });
    });
    typedTextByTarget.set(target, noted);
  }

  function restoreTypedControl(control, noted) {
    var icon = control.closest("[data-icon-control]");
    var base = noted.base === null ? null : control.form.elements.namedItem("base_" + control.name);
    if (base) {
      base.value = noted.base;
    }
    noted.shown.forEach(function (kept) {
      var field = control.form.elements.namedItem(kept.name);
      if (field) {
        field.value = kept.value;
      }
    });
    // A label allowed for one address is not allowed for another: the redrawn
    // box stays as the server drew it, and says so.
    if (control.name === "send_label" && noted.checked && noted.address !== shownAddress(control.form)) {
      var reset = control.form.querySelector("[data-egress-send-label-reset]");
      if (reset) {
        reset.hidden = control.checked;
      }
    } else if (control.type === "checkbox") {
      control.checked = noted.checked;
    } else {
      control.value = noted.value;
    }
    if (icon) {
      syncIconControl(icon, noted.value);
      return;
    }
    // The counters and toggles beside a field follow its events.
    control.dispatchEvent(new Event("input", { bubbles: true }));
    control.dispatchEvent(new Event("change", { bubbles: true }));
    if (noted.focused) {
      control.focus({ preventScroll: true });
    }
  }

  // Runs after the new section is bound, and after focus was given to its
  // result: a field being typed in when the answer came keeps the focus.
  function restoreTypedSectionText(event) {
    var target = htmxDetail(event).requestTarget;
    var noted = target ? typedTextByTarget.get(target) : null;
    var section = noted && noted.length ? document.getElementById(target.id) : null;
    var refused;
    if (!section) {
      return;
    }
    typedTextByTarget.delete(target);
    refused = !!section.querySelector(".status-error");
    Array.prototype.forEach.call(section.querySelectorAll(CARRIED_FORM_SELECTOR), function (form) {
      noted.forEach(function (entry) {
        var control = entry.form === typedFormKey(form) && entry.account === typedFormAccount(form)
          ? form.elements.namedItem(entry.name)
          : null;
        if (control && (refused || !entry.answered)) {
          restoreTypedControl(control, entry);
        }
      });
    });
  }

  function bindTypedSettingsForms() {
    if (document.body.dataset.typedSettingsFormsBound === "1" || !document.querySelector("[data-settings-typed-form]")) {
      return;
    }
    document.body.dataset.typedSettingsFormsBound = "1";
    bindSettingsDraftLeaveGuard();
    document.addEventListener(HTMX_EVENT.beforeSwap, noteTypedSectionText);
  }

