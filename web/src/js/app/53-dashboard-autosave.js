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
      // shown_day and shown_symptom are the server's record of the page, never an
      // edit: they change with a save or a refresh and must not read as a change
      // of the day.
      if (name === "csrf_token" || name === "shown_day" || name === SYMPTOM_SHOWN_FIELD) {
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

  // only, when given, names the fields to write; every other control is left as
  // it is.
  function restoreDashboardFormState(form, entries, only) {
    var selected = Object.create(null);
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
      if (only && only.indexOf(control.name) === -1) {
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
    // The fields that wait for a reading follow the restored one; left
    // disabled beside it they would drop out of the undo's own save.
    bindTemperatureInputs(root);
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

  // Returns whether the answer carried a notice.
  function notifyAutosaveNotice(response) {
    var notice;
    if (!response || typeof response.headers.get !== "function" || typeof window.showToast !== "function") {
      return false;
    }
    notice = typeof window.__ovumcyDecodeResponseNoticeHeader === "function"
      ? window.__ovumcyDecodeResponseNoticeHeader(response.headers.get("X-Ovumcy-Notice"))
      : String(response.headers.get("X-Ovumcy-Notice") || "").trim();
    if (!notice) {
      return false;
    }
    window.showToast(notice, "error");
    return true;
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
    doc = parseHTMLDocument(responseText);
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
  // hold, each beside that base (dayPatchEntries), and what the page showed
  // (shown_day), whole. A save still open changes neither: the page cannot know
  // whether it landed, and the server, which can, is told its id (stampDaySave).
  function buildDashboardAutosaveBody(form) {
    var entries = [];
    captureDashboardPersistedState(form);
    new window.FormData(form).forEach(function (value, name) {
      entries.push([name, String(value)]);
    });
    return new URLSearchParams(dayPatchEntries(form, entries, form.__ovumcyPersistedState.entries));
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
  function failDashboardAutosave(form, responseText, status, renamedSymptoms) {
    var refusal = readServerRefusal(status, responseText);
    var parsed = refusal.error;
    var message = parsed ? String(parsed.text || "").trim() : "";

    form.__ovumcyAutosaveFailed = true;
    form.__ovumcySaveRefused = true;
    setDashboardAutosaveIndicator(form, "error");
    if (message) {
      renderDaySaveFailure(form, message, "rejected", parsed.key, renamedSymptoms);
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
  var DASHBOARD_PREGNANCY_ALWAYS_PRESENT = [
    { selector: "[data-dashboard-cycle-ring]", inPlace: false },
    { selector: "[data-dashboard-cycle-day]", inPlace: false },
    { selector: "[data-dashboard-status-line]", inPlace: true }
  ];
  var DASHBOARD_PREGNANCY_ORDERED = [
    { selector: "[data-dashboard-cycle-ribbon]", anchorOnly: false },
    { selector: "[data-dashboard-prediction-explainer]", anchorOnly: false },
    { selector: "[data-dashboard-reminder-banner]", anchorOnly: false },
    { selector: "[data-dashboard-temperature-shift]", anchorOnly: false },
    { selector: "[data-dashboard-cycle-warnings]", anchorOnly: false },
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
  // server dropped hands it to the card itself: the status line draws no box
  // of its own (display: contents), and such a node cannot take focus.
  function restoreDashboardBlockFocus(header, saved) {
    var block;
    var target;

    if (!saved) {
      return;
    }
    block = header.querySelector(saved.selector) || header;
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
  // The first write of the day marks today's ribbon segment as logged.
  function dashboardRibbonTodayAwaitsLoggedMark(previousState, sentState) {
    var todaySegment;

    if (dashboardStateKey(sentState) === dashboardStateKey(previousState)) {
      return false;
    }
    todaySegment = document.querySelector("[data-dashboard-cycle-ribbon] [data-cycle-ribbon-day][data-today='true']");
    return !!todaySegment && todaySegment.getAttribute("data-logged") !== "true";
  }

  function refreshDashboardStatusHeaderIfMoved(previousState, sentState) {
    if (previousState && (
      dashboardStateValue(sentState, "pregnancy_test") !== dashboardStateValue(previousState, "pregnancy_test") ||
      dashboardStateValue(sentState, "is_period") !== dashboardStateValue(previousState, "is_period") ||
      dashboardRibbonTodayAwaitsLoggedMark(previousState, sentState)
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
      fetched = parseHTMLDocument(text);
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

  // What an accepted answer says of the day it left: the fingerprint and the
  // questions the next un-tick and delete ask. Only a caller whose answer became
  // the base (acceptDaySaveSequence) may pass it on: an older answer describes a
  // day the newer save has changed.
  function adoptDaySaveHeaders(form, header) {
    if (typeof window.__ovumcyApplyPeriodOffConfirmHeader === "function") {
      window.__ovumcyApplyPeriodOffConfirmHeader(form, header("X-Ovumcy-Period-Off-Confirm"), header("X-Ovumcy-Period-Off-Confirm-Key"), header("X-Ovumcy-Delete-Confirm"), header("X-Ovumcy-Delete-Hidden"));
    }
    if (typeof window.__ovumcyApplyDayShownHeader === "function") {
      window.__ovumcyApplyDayShownHeader(form, header("X-Ovumcy-Day-Shown"));
    }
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
    if (isReplacedDaySaveRefusal(responseText)) {
      return true;
    }
    var stale = form.__ovumcyDayPatchSentSequence
      ? isStaleDaySaveAnswer(form, form.__ovumcyDayPatchSentSequence)
      : !!form.__ovumcyDayPatchAnswerStale;
    return stale && !dayRefusalIsAccountChange(responseText);
  }

  // The saves of a page can reach the server in any order, and any number of
  // them can still be unanswered when the next one goes out. So the page numbers
  // its day writes (save_order), and the server refuses one arriving after a
  // later one that replaces it. One that landed before is judged as this page's
  // own: what it left is no change made elsewhere. A save replaces the earlier
  // saves of its own form and the earlier deletes of the day: it writes what
  // changed on that form, so refusing the save of another one (the calendar
  // re-renders a day's form while its save is open) would lose what only that
  // save carries. A delete replaces them all. Only an answer closes a write: a
  // browser fails an open fetch as the page unloads, and that request may still
  // arrive.
  var DAY_SAVE_ORDER_FIELD = "save_order";
  var daySavePage = "";
  var daySaveNumber = 0;
  var daySaveForms = 0;
  // The unanswered writes by day, each with the fields it states.
  var openDaySaves = Object.create(null);

  function daySavePath(url) {
    return String(url || "").split("?")[0];
  }

  function newDaySavePage() {
    if (!window.crypto || !window.crypto.getRandomValues) {
      return "";
    }
    return Array.prototype.map.call(window.crypto.getRandomValues(new window.Uint8Array(16)), function (byte) {
      return (byte + 256).toString(16).slice(1);
    }).join("");
  }

  function replacesDaySave(form, other) {
    return !form || !other.form || other.form === form;
  }

  // Gives the write in body its place: the page, the form (0 for a delete, which
  // passes none), the write's number, and that of the oldest unanswered write it
  // replaces, or its own. Returns the number, 0 when the page has no id.
  function stampDaySave(url, body, form) {
    var path = daySavePath(url);
    var open = openDaySaves[path] || (openDaySaves[path] = []);
    var fields = [];
    var replaced;

    daySavePage = daySavePage || newDaySavePage();
    if (!daySavePage) {
      return 0;
    }
    if (form && !form.__ovumcyDaySaveForm) {
      form.__ovumcyDaySaveForm = daySaveForms += 1;
    }
    body.forEach(function (value, name) {
      if (name.indexOf(DAY_PATCH_BASE_PREFIX) === 0) {
        fields.push(name.slice(DAY_PATCH_BASE_PREFIX.length));
      }
    });
    daySaveNumber += 1;
    replaced = open.filter(function (other) {
      return replacesDaySave(form, other);
    })[0];
    body.append(DAY_SAVE_ORDER_FIELD, [
      daySavePage,
      form ? form.__ovumcyDaySaveForm : 0,
      daySaveNumber,
      replaced ? replaced.number : daySaveNumber
    ].join("."));
    open.push({ number: daySaveNumber, form: form, fields: fields });
    return daySaveNumber;
  }

  // An accepted write settles the ones it replaced too: each landed before it,
  // or will be refused.
  function daySaveAnswered(url, number, accepted) {
    var path = daySavePath(url);
    var open = openDaySaves[path] || [];
    var answered = open.filter(function (other) {
      return other.number === number;
    })[0];
    if (!answered) {
      return;
    }
    openDaySaves[path] = open.filter(function (other) {
      return other !== answered &&
        !(accepted && other.number < number && replacesDaySave(answered.form, other));
    });
  }

  // The fields the open saves of form state.
  function openDaySaveWrites(form) {
    var names = [];
    Object.keys(openDaySaves).forEach(function (path) {
      openDaySaves[path].forEach(function (other) {
        if (other.form && other.form === form) {
          names = names.concat(other.fields);
        }
      });
    });
    return names.filter(function (name, index) {
      return names.indexOf(name) === index;
    });
  }

  function isReplacedDaySaveRefusal(responseText) {
    var parsed = parseServerStatusError(String(responseText || ""));
    return !!parsed && parsed.key === "daylog.save_replaced";
  }

  // The htmx half: a day form's save, and the delete of a day.
  function stampHtmxDayWrite(event) {
    var ctx = htmxDetail(event).ctx;
    var request = ctx ? ctx.request : null;
    var source = ctx ? ctx.sourceElement : null;
    var verb = request ? String(request.method || "").toUpperCase() : "";
    var isSave = verb === "PATCH" && !!(source && source.matches && source.matches(DAY_SAVE_FORM_SELECTOR));
    var body;

    if (!request || !/^\/api\/v1\/days\/[^/]+$/.test(daySavePath(request.action))) {
      return;
    }
    // A DELETE's fields are still lifted out here; the listener that puts them
    // back runs after this one (keepDeleteBodyOutOfURL, htmx-setup.js).
    body = verb === "DELETE" ? ctx.ovumcyDeleteBody || request.body : request.body;
    if ((!isSave && verb !== "DELETE") || !body || typeof body.append !== "function") {
      return;
    }
    ctx.ovumcyDaySaveNumber = stampDaySave(request.action, body, isSave ? source : null);
  }

  function forgetAnsweredDaySave(event) {
    var detail = htmxDetail(event);
    // A save refused as replaced stays open (sendKeepaliveOnPageHide).
    if (detail.ctx && detail.ctx.ovumcyDaySaveNumber && detail.xhr &&
      (detail.successful || !isReplacedDaySaveRefusal(detail.xhr.responseText))) {
      daySaveAnswered(detail.ctx.request.action, detail.ctx.ovumcyDaySaveNumber, detail.successful);
    }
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
    // body or an older one.
    form.__ovumcyAutosaveInFlightVersion = requestVersion;
    form.__ovumcyAutosaveNoticeShown = false;
    // Every save rides a keepalive request, not only the unload flush: a save
    // the debounce already put on the wire is one the owner has seen start, and
    // a reload or a closed tab must not cancel it. One request carries the
    // edit; nothing is re-sent behind it. The body stays well inside the
    // browser's 64 KiB keepalive budget — the note is capped at 2000
    // characters, under 18 KiB URL-encoded.
    var saveNumber = stampDaySave(url, body, form);
    form.__ovumcyAutosaveInFlight = window.fetch(url, {
      method: method,
      credentials: "same-origin",
      keepalive: true,
      headers: headers,
      body: body.toString()
    }).then(requireOwnAnswer).then(function (response) {
      daySaveAnswered(url, saveNumber, response.ok);
      reloadOnRefreshHeader(response);
      if (!response.ok) {
        return response.text().catch(function () {
          return "";
        }).then(function (text) {
          if (staleDayRefusalIgnored(form, sentSequence, text)) {
            return true;
          }
          // Superseded, not failed: the form stays dirty until the save that
          // replaced this one, or the next, is accepted.
          if (isReplacedDaySaveRefusal(text)) {
            return false;
          }
          failDashboardAutosave(form, text, response.status, response.headers.get("X-Ovumcy-Symptoms-Renamed"));
          // Only a refused un-tick answers a refusal with a new shown_day.
          if (response.headers.get("X-Ovumcy-Day-Shown")) {
            window.__ovumcyRevertRefusedPeriodOff(form, response.headers.get("X-Ovumcy-Day-Shown"), response.headers.get("X-Ovumcy-Period-Off-Confirm"), response.headers.get("X-Ovumcy-Period-Off-Confirm-Key"));
            // Ticking the box again must not send a save that clears the notice.
            clearDashboardAutosaveTimers(form);
            form.__ovumcyAutosaveFailed = true;
          }
          return false;
        });
      }
      form.__ovumcyAutosaveNoticeShown = notifyAutosaveNotice(response);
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
          form.__ovumcyAutosaveUndoAfter = sentState.entries;
        }
        form.__ovumcyPersistedState = sentState;
        noteSaveAcceptedDuringClear(form, previousState.entries, sentState.entries);
        adoptDaySaveHeaders(form, function (name) {
          return response.headers.get(name);
        });
      }
      form.__ovumcyAutosaveFailed = false;
      form.__ovumcySaveRefused = false;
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
    var sentVersion;
    if (!form) {
      return;
    }
    sentVersion = form.__ovumcyDayPatchSentVersion;
    delete form.__ovumcyDayPatchSentVersion;
    // An edit made after the request left is not in it: its mark and its
    // pending autosave stay.
    if (sentVersion !== undefined && (form.__ovumcyAutosaveVersion || 0) !== sentVersion) {
      if (!form.__ovumcyAutosaveInFlight) {
        setDashboardAutosaveIndicator(form, "idle");
      }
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

  // The page's own field order: states are compared entry by entry.
  function inFormOrder(form, entries) {
    var order = Array.prototype.map.call(form.elements, function (control) {
      return control.name;
    });
    return entries.sort(function (left, right) {
      return order.indexOf(left[0]) - order.indexOf(right[0]);
    });
  }

  // A save accepted while a clear is out wrote what differed from its base. A
  // refused clear must not take those fields back to what it held before them.
  function noteSaveAcceptedDuringClear(form, before, sent) {
    var held = form.__ovumcyHeldDay;
    var written;
    function wrote(entry) {
      return written.indexOf(entry[0]) !== -1;
    }
    if (!held) {
      return;
    }
    written = dashboardStepFields(before, sent).filter(function (name) {
      return DAY_PATCH_PASSTHROUGH.indexOf(name) === -1;
    });
    held.base = {
      empty: held.base.empty && !written.length,
      entries: inFormOrder(form, held.base.entries.filter(function (entry) {
        return !wrote(entry);
      }).concat(sent.filter(wrote)))
    };
  }

  // "Clear today" sits outside the form. Once it is sent, what the form still
  // waited to save belongs to the day being removed: the pending autosave is
  // called off and the form as it stands becomes the base, so that only a later
  // edit is written. A refused clear puts all of it back.
  function holdDashboardEditsForClear(event) {
    var detail = htmxDetail(event);
    var button = detail.elt;
    var date;
    if (!detail.ctx || !button || !button.matches || !button.matches("[data-dashboard-clear-button]")) {
      return;
    }
    date = button.getAttribute("data-dashboard-date");
    Array.prototype.forEach.call(document.querySelectorAll("[data-dashboard-save-form]"), function (form) {
      if (form.getAttribute("data-dashboard-date") !== date) {
        return;
      }
      captureDashboardPersistedState(form);
      form.__ovumcyHeldDay = detail.ctx.ovumcyHeldDay = {
        form: form,
        base: form.__ovumcyPersistedState,
        dirty: form.dataset.autosaveDirty === "true"
      };
      clearDashboardAutosaveTimers(form);
      delete form.dataset.autosaveDirty;
      form.__ovumcyPersistedState = dashboardFormState(form, true);
    });
  }

  function releaseDashboardEditsAfterClear(event) {
    var detail = htmxDetail(event);
    var held = detail.ctx ? detail.ctx.ovumcyHeldDay : null;
    if (!held || !detail.finished) {
      return;
    }
    held.form.__ovumcyHeldDay = null;
    if (detail.successful) {
      return;
    }
    held.form.__ovumcyPersistedState = held.base;
    if (held.dirty) {
      markDashboardAutosaveDirty(held.form);
    }
  }

  // The fields one save changed: what an undo of it may write.
  function dashboardStepFields(before, after) {
    var was = groupDayEntries(before);
    var became = groupDayEntries(after);
    return was.order.concat(became.order).filter(function (name, index, names) {
      return names.indexOf(name) === index && !sameDayValues(was.values[name], became.values[name]);
    });
  }

  // The delete did not happen, so the server still holds what the undo took
  // off the form. A field edited again since keeps the newer value.
  function putBackUndoneStep(form, undoState, typed, stepFields) {
    var now = groupDayEntries(dashboardFormEntries(form));
    var restored = groupDayEntries(undoState.entries);
    restoreDashboardFormState(form, typed, stepFields.filter(function (name) {
      return sameDayValues(now.values[name], restored.values[name]);
    }));
  }

  // Undoing the first save of a day that was empty cannot be expressed as
  // another upsert: an empty entry is an absent entry, so the undo issues the
  // same DELETE the "clear today" action does.
  // typed is what the form held before the undo restored its stepFields.
  function runDashboardUndoClear(form, undoState, typed, stepFields) {
    var url = String(form.getAttribute("data-autosave-clear-url") || "").trim();
    if (!url) {
      return Promise.resolve(false);
    }

    var sentSequence = nextDaySaveSequence(form);
    var sentVersion = form.__ovumcyAutosaveVersion || 0;
    var reloadAfterSave = null;
    var shown = form.querySelector('input[name="shown_day"]');
    // Text the step did not write and no save has sent is a newer edit of the
    // day being deleted: it is saved on the empty day, as if typed meanwhile.
    if (dashboardStateKey(dashboardFormState(form)) !== dashboardStateKey(undoState)) {
      form.__ovumcyAutosaveVersion = sentVersion + 1;
      form.dataset.autosaveDirty = "true";
    }
    form.__ovumcyAutosaveNoticeShown = false;
    setDashboardAutosaveIndicator(form, "saving");
    var deletion = new URLSearchParams(shown ? { shown_day: shown.value } : undefined);
    var deletionNumber = stampDaySave(url, deletion, null);
    form.__ovumcyAutosaveInFlight = window.fetch(url, {
      method: "DELETE",
      credentials: "same-origin",
      // Started is started: like every autosave, the undo outlives the page.
      keepalive: true,
      headers: dashboardRequestHeaders(form),
      body: deletion.toString() || undefined
    }).then(requireOwnAnswer).then(function (response) {
      daySaveAnswered(url, deletionNumber, response.ok);
      reloadOnRefreshHeader(response);
      if (!response.ok) {
        return response.text().catch(function () {
          return "";
        }).then(function (text) {
          if (staleDayRefusalIgnored(form, sentSequence, text)) {
            return true;
          }
          putBackUndoneStep(form, undoState, typed, stepFields);
          failDashboardAutosave(form, text, response.status);
          return false;
        });
      }
      if (acceptDaySaveSequence(form, sentSequence)) {
        form.__ovumcyPersistedState = undoState;
      }
      form.__ovumcyAutosaveFailed = false;
      form.__ovumcySaveRefused = false;
      setDashboardAutosaveIndicator(form, "saved");
      // Something typed while the delete was on its way is still on the page
      // only: it is saved on the now empty day before the page reloads.
      if ((form.__ovumcyAutosaveVersion || 0) !== sentVersion) {
        reloadAfterSave = response;
        return true;
      }
      delete form.dataset.autosaveDirty;
      // The day is gone server-side, and the page around the journal (cycle
      // day, warnings, the clear action itself) was rendered against it. The
      // clear endpoint asks for the dashboard back; honor it.
      reloadDashboardAfterUndo(response);
      return true;
    }).catch(function () {
      if (staleDayRefusalIgnored(form, sentSequence, "")) {
        return true;
      }
      putBackUndoneStep(form, undoState, typed, stepFields);
      failDashboardAutosave(form, "");
      return false;
    }).finally(function () {
      form.__ovumcyAutosaveInFlight = null;
    });

    return form.__ovumcyAutosaveInFlight.then(function (cleared) {
      if (!reloadAfterSave) {
        return cleared;
      }
      return runDashboardAutosave(form).then(function (saved) {
        if (saved && form.dataset.autosaveDirty !== "true") {
          reloadDashboardAfterUndo(reloadAfterSave);
        }
        return saved;
      });
    });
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
    var typed = dashboardFormEntries(form);
    var stepFields = dashboardStepFields(undoState.entries, form.__ovumcyAutosaveUndoAfter);
    restoreDashboardFormState(form, undoState.entries, stepFields);

    if (undoState.empty) {
      return runDashboardUndoClear(form, undoState, typed, stepFields);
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
  // A page that comes back from the back/forward cache reads the answer of the
  // save it left with. An accepted one is the base from then on, as any save's
  // is: with the older base a field put back to it would read as unchanged, and
  // the page would show a value that is not the stored one and owe nothing.
  function acceptPageHideDaySave(form, request) {
    var previousState = isDashboardSaveForm(form) ? form.__ovumcyPersistedState : null;
    form.__ovumcyDaySaveInFlight = null;
    if (!request.sent || !acceptDaySaveSequence(form, request.sequence)) {
      return false;
    }
    setDayFormBase(form, request.sent, false);
    if (previousState) {
      form.__ovumcyAutosaveUndo = null;
      noteSaveAcceptedDuringClear(form, previousState.entries, request.sent);
    }
    return true;
  }

  function sendKeepaliveOnPageHide(form, request) {
    window.fetch(request.url, {
      method: request.method,
      credentials: "same-origin",
      keepalive: true,
      headers: request.headers,
      body: request.body
    }).then(requireOwnAnswer).then(function (response) {
      if (response.ok) {
        daySaveAnswered(request.url, request.saveNumber, true);
        if (acceptPageHideDaySave(form, request)) {
          adoptDaySaveHeaders(form, function (name) {
            return response.headers.get(name);
          });
        }
        return null;
      }
      // "Replaced" can be the answer to a second copy of a save whose first one
      // was stored, so that save stays open: the next one still replaces it.
      return response.text().then(function (text) {
        if (!isReplacedDaySaveRefusal(text)) {
          daySaveAnswered(request.url, request.saveNumber, false);
        }
      });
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
  // The open request and this one are unordered on the wire: the server refuses
  // the older one when it arrives after the newer (stampDaySave).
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
      var body = buildDashboardAutosaveBody(form);
      var saveNumber = stampDaySave(endpoint.url, body, form);
      request = {
        method: endpoint.method,
        url: endpoint.url,
        headers: dashboardRequestHeaders(form),
        body: body.toString(),
        saveNumber: saveNumber,
        sent: dashboardFormEntries(form),
        sequence: nextDaySaveSequence(form)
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
    sendKeepaliveOnPageHide(form, request);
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
        if (forms[index].__ovumcyAutosaveInFlight || forms[index].__ovumcyDaySaveInFlight ||
          (!takeLeaveAgreement(forms[index]) && dashboardFormHoldsUnsavedEdits(forms[index]))) {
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

  // An explicit Save goes out through htmx on a fetch, which the browser
  // cancels with the page. The body that request carries is noted
  // when it is sent, so the unload path can hand that same body — not
  // whatever the form holds by then — to a keepalive request that outlives
  // the page. The day upsert is a full-form, idempotent PUT: should the
  // original also land, the second write changes nothing.
  function rememberDaySaveInFlight(event) {
    var form = dayEditorFormFromEvent(event);
    var ctx = htmxDetail(event).ctx;
    var request = ctx ? ctx.request : null;
    var verb;

    if (!form || !request || ctx.sourceElement !== form) {
      return;
    }
    verb = String(request.method || "").toUpperCase();
    if (!verb || verb === "GET") {
      return;
    }
    form.__ovumcyDaySaveInFlight = {
      method: verb,
      url: String(request.action || ""),
      // htmx 4 leaves the content type to fetch, which infers it from a
      // URLSearchParams body; resent as a string, the body needs it named.
      headers: Object.assign({ "Content-Type": "application/x-www-form-urlencoded;charset=UTF-8" }, request.headers || {}),
      body: new URLSearchParams(request.body || "").toString(),
      saveNumber: ctx.ovumcyDaySaveNumber,
      sent: form.__ovumcyDayPatchSentEntries,
      sequence: form.__ovumcyDayPatchSentSequence,
      resent: false
    };
  }

  function forgetDaySaveInFlight(event) {
    var form = dayEditorFormFromEvent(event);
    // Only an answer ends the save. Chromium fails an open fetch with a network
    // error when the page unloads, before pagehide, and the resend there still
    // needs the note; after a real network failure it stays too, so leaving
    // the unsaved entry still asks and still resends it.
    if (form && htmxDetail(event).xhr) {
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
    sendKeepaliveOnPageHide(form, pending);
  }

  // Whether the calendar's day form holds something its Save has not stored.
  // The cycle-start answer is not a day field, but it is typed in all the same.
  function dayEditorFormHoldsEdits(form) {
    var current = dashboardFormEntries(form);
    var base = dayFormBaseEntries(form);
    return form.classList.contains("htmx-request") ||
      changedDayFieldNames(current, base).length > 0 ||
      !sameDayValues(groupDayEntries(current).values.cycle_start, groupDayEntries(base).values.cycle_start);
  }

  function dayEditorFormsWithEdits() {
    return Array.prototype.filter.call(document.querySelectorAll("[data-day-editor-form]"), dayEditorFormHoldsEdits);
  }

  // The owner agreed to leave without saving: the browser's prompt does not ask
  // again, and a save that failed earlier is not sent behind that answer. One
  // still on the wire was pressed, so it keeps its resend.
  function agreeToLeaveForm(form) {
    form.__ovumcyLeaveAgreed = true;
    if (form.matches("[data-day-editor-form]") && !form.classList.contains("htmx-request")) {
      form.__ovumcyDaySaveInFlight = null;
    }
  }

  // Good for one leave: a page that stays after all asks again.
  function takeLeaveAgreement(form) {
    var agreed = form.__ovumcyLeaveAgreed === true;
    form.__ovumcyLeaveAgreed = false;
    return agreed;
  }

  // The dashboard saves by itself, so it asks only about text that saving did
  // not take: the last save was refused or never arrived, or the page holds the
  // edit back because the temperature cannot be sent. Leaving still sends it
  // once more, which is why the question does not say it will be dropped.
  function dashboardFormHoldsRefusedEdits(form) {
    return changedDayFieldNames(dashboardFormEntries(form), dayFormBaseEntries(form)).length > 0 &&
      (form.__ovumcySaveRefused === true || !validateTemperatureInputs(form, false));
  }

  // An edit still waiting for its save goes out as the page closes, where nobody
  // sees it refused: a field changed on another device since keeps that value.
  function dashboardFormHoldsUnsavedEdits(form) {
    return dashboardFormHoldsRefusedEdits(form) || (form.dataset.autosaveDirty === "true" &&
      changedDayFieldNames(dashboardFormEntries(form), dayFormBaseEntries(form)).length > 0);
  }

  // A sign-out ends the session before the page goes, so the save of its
  // pagehide would be refused: what is typed is sent when the button is pressed,
  // while its confirmation is still open.
  function saveDashboardEditsNow() {
    Array.prototype.forEach.call(document.querySelectorAll("[data-dashboard-save-form]"), function (form) {
      if (form.dataset.autosaveDirty === "true" && !form.__ovumcyAutosaveFailed) {
        runDashboardAutosave(form);
      }
    });
  }

  function dashboardFormsWithRefusedEdits() {
    return Array.prototype.filter.call(document.querySelectorAll("[data-dashboard-save-form]"), dashboardFormHoldsRefusedEdits);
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
  var DAY_PATCH_PASSTHROUGH = ["csrf_token", "day_form_account", "source", "ack_period_tip", "shown_day"];
  // Not day fields either, but an answer: the inline cycle-start confirmation
  // goes out with the save that changed it and no other. Riding along on every
  // save, a yes given once was given again by each later edit of the day, and
  // re-marked a start the owner had since un-marked.
  var DAY_PATCH_SENT_WHEN_CHANGED = ["cycle_start"];
  // The method override names the full write a submit without this script
  // posts; the partial write carries none.
  var DAY_PATCH_DROPPED = ["_method", "shown_symptom"];
  // The names the form shows its symptoms under. They go out beside symptom_ids
  // only (dayPatchEntries), which they qualify.
  var SYMPTOM_SHOWN_FIELD = "shown_symptom";
  // An unchecked checkbox posts nothing, and a field a partial write leaves
  // out keeps its stored value: turning the period off is sent as an explicit
  // false, never inferred from absence.
  var DAY_PATCH_EXPLICIT_FALSE = ["is_period"];

  function groupDayEntries(entries) {
    var grouped = { values: Object.create(null), order: [] };
    (entries || []).forEach(function (entry) {
      if (!Object.prototype.hasOwnProperty.call(grouped.values, entry[0])) {
        grouped.values[entry[0]] = [];
        grouped.order.push(entry[0]);
      }
      grouped.values[entry[0]].push(entry[1]);
    });
    return grouped;
  }

  // A checkbox group posts its members in markup order; the set is the value. A
  // field waiting for a reading is disabled, so it has no entry where a freshly
  // read page lists it empty: both are no value.
  function sameDayValues(left, right) {
    var a = (left || []).filter(Boolean).sort();
    var b = (right || []).filter(Boolean).sort();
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

  // shownSymptoms: the names on screen when the save was pressed, now when not
  // given.
  function dayPatchEntries(form, currentEntries, baseEntries, shownSymptoms) {
    var current = groupDayEntries(currentEntries);
    var base = groupDayEntries(baseEntries);
    var changed = changedDayFieldNames(currentEntries, baseEntries);
    var out = [];

    // A field an open save is writing is named even when it was put back to the
    // base since: left out, the open save's value would stay stored.
    openDaySaveWrites(form).forEach(function (name) {
      if (changed.indexOf(name) === -1) {
        changed.push(name);
      }
    });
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
      pushDayPatchField(out, DAY_PATCH_BASE_PREFIX + name, name, base.values[name]);
    });
    if (changed.indexOf("symptom_ids") !== -1) {
      (shownSymptoms || shownSymptomValues(form)).forEach(function (value) {
        out.push([SYMPTOM_SHOWN_FIELD, value]);
      });
    }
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
  // The request body is replaced, so the unload guard notes the body that was
  // actually sent.
  function convertDaySaveToPatch(event) {
    var ctx = htmxDetail(event).ctx;
    var request = ctx ? ctx.request : null;
    var form = ctx ? ctx.sourceElement : null;
    var sent = [];
    var formData;
    var owner = dayEditorFormFromEvent(event);

    // Any request of the form starts with no stale verdict: the last answered
    // save's is not this one's.
    if (owner) {
      owner.__ovumcyDayPatchAnswerStale = false;
    }
    if (!form || !form.matches || !form.matches(DAY_SAVE_FORM_SELECTOR)) {
      return;
    }
    if (String(request.method || "").toLowerCase() !== "put" || !request.body || typeof request.body.forEach !== "function") {
      return;
    }
    request.body.forEach(function (value, name) {
      sent.push([name, String(value)]);
    });
    formData = new window.FormData();
    dayPatchEntries(form, sent, dayFormBaseEntries(form)).forEach(function (entry) {
      formData.append(entry[0], entry[1]);
    });
    request.method = "PATCH";
    request.body = formData;
    // htmx holds a save made while another is open, or drops it: only the
    // request that goes out may describe what is on the wire.
    ctx.ovumcyDayPatch = {
      sent: sent.filter(function (entry) {
        return entry[0] !== "csrf_token" && entry[0] !== SYMPTOM_SHOWN_FIELD;
      }),
      shownSymptoms: shownSymptomValues(form),
      version: form.__ovumcyAutosaveVersion || 0,
      held: !!form.__ovumcyDayPatchSentEntries
    };
    if (!ctx.ovumcyDayPatch.held) {
      noteDayPatchSent(form, ctx.ovumcyDayPatch);
    }
  }

  function noteDayPatchSent(form, patch) {
    form.__ovumcyDayPatchSentEntries = patch.sent;
    form.__ovumcyDayPatchSentSequence = nextDaySaveSequence(form);
    form.__ovumcyDayPatchSentVersion = patch.version;
  }

  // A held save's body was built before the open one was answered. What was
  // pressed is compared again with what that answer left. A symptom goes out
  // under the name it was chosen under, also when the form shows another since.
  function issueHeldDayPatch(event) {
    var ctx = htmxDetail(event).ctx;
    var patch = ctx ? ctx.ovumcyDayPatch : null;
    var form = ctx ? ctx.sourceElement : null;
    var body;
    var token;
    if (!patch || !patch.held) {
      return;
    }
    patch.held = false;
    patch.sent = patch.sent.map(function (entry) {
      return entry[0] === "shown_day" ? [entry[0], shownDayValue(form)] : entry;
    });
    body = new URLSearchParams(dayPatchEntries(form, patch.sent, dayFormBaseEntries(form), patch.shownSymptoms));
    token = ctx.request.body && ctx.request.body.get("csrf_token");
    if (token) {
      body.set("csrf_token", token);
    }
    ctx.request.body = body;
    noteDayPatchSent(form, patch);
  }

  // An accepted save is the new base: the next edit is based on what it left —
  // unless a later save's answer (the autosave's) already became the base.
  function promoteDaySaveBase(event) {
    var form = dayEditorFormFromEvent(event);
    var detail = htmxDetail(event);
    var previousState;
    if (!form || !form.__ovumcyDayPatchSentEntries || !detail.finished) {
      return;
    }
    form.__ovumcyDayPatchAnswerStale = isStaleDaySaveAnswer(form, form.__ovumcyDayPatchSentSequence);
    if (!form.__ovumcyDayPatchAnswerStale) {
      form.__ovumcySaveRefused = !detail.successful &&
        !isReplacedDaySaveRefusal(detail.xhr ? detail.xhr.responseText : "");
    }
    if (detail.successful && acceptDaySaveSequence(form, form.__ovumcyDayPatchSentSequence)) {
      previousState = isDashboardSaveForm(form) ? form.__ovumcyPersistedState : null;
      setDayFormBase(form, form.__ovumcyDayPatchSentEntries, false);
      if (detail.xhr) {
        adoptDaySaveHeaders(form, detail.xhr.getResponseHeader);
      }
      if (previousState) {
        noteSaveAcceptedDuringClear(form, previousState.entries, form.__ovumcyDayPatchSentEntries);
      }
      refreshDashboardStatusHeaderIfMoved(previousState, form.__ovumcyPersistedState);
      // A save held behind another carries the text of when it was pressed. What
      // was typed since may already have been saved, and is now older again on
      // the server than on the page: it is owed once more.
      if (previousState && form.dataset.autosaveDirty !== "true" &&
        changedDayFieldNames(dashboardFormEntries(form), form.__ovumcyDayPatchSentEntries).length > 0) {
        markDashboardAutosaveDirty(form);
      }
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

  function shownDayValue(form) {
    var input = form.querySelector('input[name="shown_day"]');
    return input ? input.value : "";
  }

  // The middle part of shown_day covers what an un-tick would do.
  function periodShownPart(form) {
    return shownDayValue(form).split(".")[1] || "";
  }

  var DAY_READING_FIELDS = ["bbt", "bbt_excluded", "bbt_time", "bbt_site", "new_thermometer"];

  // Clearing a reading drops its details, so it is refused when only they
  // changed elsewhere (the last part of shown_day). The reading itself then
  // looks untouched by the other side, and "take theirs" has to name it.
  function readingClearedOverNewerDetails(form, freshForm, current, theirs) {
    var mine = (current.values.bbt || []).join("");
    var stored = (theirs.values.bbt || []).join("");
    return !mine && !!stored && shownDayValue(form).split(".")[2] !== shownDayValue(freshForm).split(".")[2];
  }

  // A form merged with the freshly read day has been shown that day: it takes
  // that page's shown_day and the question its period toggle asks.
  function adoptShownDay(form, freshForm) {
    var toggle = freshForm.querySelector("input[data-period-toggle]");
    if (typeof window.__ovumcyApplyDayShownHeader === "function") {
      window.__ovumcyApplyDayShownHeader(form, shownDayValue(freshForm));
    }
    if (toggle && typeof window.__ovumcyApplyPeriodOffConfirmHeader === "function") {
      window.__ovumcyApplyPeriodOffConfirmHeader(
        form,
        encodeURIComponent(toggle.getAttribute("data-period-off-confirm") || ""),
        toggle.getAttribute("data-period-off-confirm-key")
      );
    }
    // The delete control took the fresh shown_day with the form, so it has to
    // ask the fresh question too.
    if (typeof window.__ovumcyAdoptDeleteConfirm === "function") {
      window.__ovumcyAdoptDeleteConfirm(form, freshForm);
    }
  }

  function shownSymptomInputs(form) {
    return form && form.querySelectorAll
      ? Array.prototype.slice.call(form.querySelectorAll('input[name="' + SYMPTOM_SHOWN_FIELD + '"]'))
      : [];
  }

  function shownSymptomValues(form) {
    return shownSymptomInputs(form).map(function (input) {
      return input.value;
    });
  }

  // The options of form take the names freshForm shows. A renamed one goes back
  // to what is stored: its owner chose the old name, and answers for the new one.
  // One freshForm does not offer is archived, which says nothing of its name: its
  // choice goes back only when the refusal names it (refused, a list of ids).
  function adoptSymptomNames(form, freshForm, refused) {
    var stored = groupDayEntries(dayFormBaseEntries(form)).values.symptom_ids || [];
    var fresh = Object.create(null);
    shownSymptomInputs(freshForm).forEach(function (input) {
      fresh[input.value.split(".")[0]] = input;
    });
    shownSymptomInputs(form).forEach(function (input) {
      var id = input.value.split(".")[0];
      var option;
      var freshOption;
      var box;
      if (fresh[id] && fresh[id].value === input.value) {
        return;
      }
      option = input.closest(".choice-option");
      box = option.querySelector('input[name="symptom_ids"]');
      if (!fresh[id]) {
        if (refused.indexOf(id) !== -1) {
          box.checked = stored.indexOf(id) !== -1;
        }
        return;
      }
      input.value = fresh[id].value;
      freshOption = fresh[id].closest(".choice-option");
      box.checked = stored.indexOf(id) !== -1;
      box.setAttribute("data-symptom-name", freshOption.querySelector('input[name="symptom_ids"]').getAttribute("data-symptom-name") || "");
      option.querySelector(".chip").setAttribute("title", freshOption.querySelector(".chip").getAttribute("title") || "");
      [".symptom-label", ".symptom-icon"].forEach(function (part) {
        option.querySelector(part).textContent = freshOption.querySelector(part).textContent;
      });
    });
  }

  // A save was refused because a symptom it changes was renamed. The rest of the
  // form, its bases and what it was shown stay as they are, so the next save of
  // it is judged by the same rules.
  function refreshRenamedSymptoms(form, refused) {
    var url = String(form.getAttribute("data-day-conflict-refresh-url") || "").trim();
    var headers = dashboardRequestHeaders(form);
    if (!url || typeof window.fetch !== "function") {
      return Promise.resolve(false);
    }
    delete headers["Content-Type"];
    headers.Accept = "text/html";
    return window.fetch(url, { method: "GET", credentials: "same-origin", headers: headers }).then(function (response) {
      return response.ok ? response.text() : "";
    }).then(function (text) {
      var fresh = text
        ? parseHTMLDocument(text).querySelector(isDashboardSaveForm(form) ? "[data-dashboard-save-form]" : "[data-day-editor-form]")
        : null;
      if (!fresh || fresh.getAttribute("hx-put") !== form.getAttribute("hx-put")) {
        return false;
      }
      adoptSymptomNames(form, fresh, String(refused || "").split(","));
      return true;
    }).catch(function () {
      // The names on screen stay, and the next save is refused the same way.
      return false;
    });
  }

  window.__ovumcyRefreshRenamedSymptoms = refreshRenamedSymptoms;

  // What a day form can hold, by field: any text, or one of the options of a
  // group. shown says that the owner sees a control for it.
  function dayFormSlots(form) {
    var slots = Object.create(null);
    Array.prototype.forEach.call(form.elements, function (control) {
      var slot;
      if (!control.name || !isDayFieldName(control.name)) {
        return;
      }
      slot = slots[control.name] = slots[control.name] || { text: false, shown: false, list: false, options: [] };
      slot.shown = slot.shown || control.type !== "hidden";
      if (control.type === "checkbox" || control.type === "radio") {
        slot.options.push(control.value);
        slot.list = slot.list || control.type === "checkbox";
      } else {
        slot.text = true;
      }
    });
    return slots;
  }

  // Whether freshSlots offers the owner a field, or an option, that slots lacks.
  function dayFormLacks(slots, freshSlots) {
    return Object.keys(freshSlots).some(function (name) {
      return freshSlots[name].shown && (!slots[name] || freshSlots[name].options.some(function (option) {
        return slots[name].options.indexOf(option) === -1;
      }));
    });
  }

  // Each option of a list (a symptom, a cycle factor) is a record of its own.
  // One this edit did not change keeps what is stored, above all one the open
  // form never offered.
  function mergeDayListOptions(mine, base, theirs) {
    function has(values, option) {
      return (values || []).indexOf(option) !== -1;
    }
    return (mine || []).concat(theirs || []).filter(function (option, index, options) {
      if (options.indexOf(option) !== index) {
        return false;
      }
      return has(mine, option) !== has(base, option) ? has(mine, option) : has(theirs, option);
    });
  }

  // What the fresh page's list cannot say of the options this edit still changes.
  // One it no longer offers (a symptom archived since) is carried over. One
  // renamed since goes out under the name it was chosen under, so the server
  // refuses it and the page shows the new name (refreshRenamedSymptoms).
  function carryChangedOptions(form, freshForm, changed) {
    Array.prototype.forEach.call(form.querySelectorAll('input[type="checkbox"]'), function (box) {
      var option = box.closest(".choice-option");
      var others = Array.prototype.filter.call(freshForm.querySelectorAll('input[type="checkbox"]'), function (other) {
        return other.name === box.name;
      });
      var same = others.filter(function (other) {
        return other.value === box.value;
      })[0];
      var shown;
      var freshShown;
      if (!option || !others.length || !changed(box)) {
        return;
      }
      if (!same) {
        others[others.length - 1].closest(".choice-option").after(freshForm.ownerDocument.importNode(option, true));
        return;
      }
      shown = shownSymptomInputs(option)[0];
      freshShown = shownSymptomInputs(same.closest(".choice-option"))[0];
      if (shown && freshShown) {
        freshShown.value = shown.value;
      }
    });
  }

  // The fields of the day as the server renders it now, in the place of the ones
  // form was opened with. The form element stays, with its listeners and state.
  function takeFreshDayFields(form, freshForm) {
    var nodes = Array.prototype.map.call(freshForm.childNodes, importDashboardNode);
    form.replaceChildren.apply(form, nodes);
    initCSPFriendlyComponents();
    if (window.htmx && typeof window.htmx.process === "function") {
      Array.prototype.forEach.call(form.children, function (node) {
        window.htmx.process(node);
      });
    }
  }

  // The owner's answer to a refused save. The day is read again as the server
  // renders it now. A field this edit did not change takes the stored value; a
  // field both sides changed takes the owner's choice, "keep mine" of a list
  // option by option (mergeDayListOptions); a field only this edit changed stays.
  // The stored day becomes the new base, so "keep mine" re-sends against it and
  // wins, while "take theirs" leaves only this edit's other changes to send.
  //
  // The two pages may not offer the same fields: Settings hid or showed some
  // since, or a symptom was added. A field the open form lacks has no entry
  // there, which would read as cleared by the owner, so the form takes the fresh
  // page's fields first. One the fresh page lacks keeps its value and its base on
  // the page: it is not sent, unless it was typed in, and then the server says
  // that it is hidden. With such text the form keeps its own fields, and what it
  // cannot show enters neither its base nor what it says it was shown.
  function applyDaySaveConflictChoice(form, freshForm, choice) {
    var freshEntries = dashboardFormEntries(freshForm);
    var currentEntries = dashboardFormEntries(form);
    var baseEntries = dayFormBaseEntries(form);
    var base = groupDayEntries(baseEntries);
    var current = groupDayEntries(currentEntries);
    var theirs = groupDayEntries(freshEntries);
    var freshSlots = dayFormSlots(freshForm);
    var slots = dayFormSlots(form);
    var merged = [];
    var takeReading = choice === "theirs" && readingClearedOverNewerDetails(form, freshForm, current, theirs);
    var periodQuestionMoved = periodShownPart(form) !== periodShownPart(freshForm);
    var lacksFields = dayFormLacks(slots, freshSlots);
    var typedHidden = changedDayFieldNames(currentEntries, baseEntries).some(function (name) {
      return !freshSlots[name];
    });

    function holds(entries, box) {
      return entries.some(function (entry) {
        return entry[0] === box.name && entry[1] === box.value;
      });
    }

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
      if (mineChanged && choice === "mine" && freshSlots[name] && freshSlots[name].list) {
        picked = mergeDayListOptions(current.values[name], base.values[name], theirs.values[name]);
      }
      // An un-tick answered another question than the fresh page asks is not
      // carried over: the owner un-ticks again and is asked.
      if (name === "is_period" && !(picked || []).length && periodQuestionMoved) {
        picked = theirs.values[name];
      }
      if (takeReading && DAY_READING_FIELDS.indexOf(name) !== -1) {
        picked = theirs.values[name];
      }
      if (!freshSlots[name]) {
        picked = current.values[name];
      }
      (picked || []).forEach(function (value) {
        merged.push([name, value]);
      });
    });

    if (lacksFields && !typedHidden) {
      carryChangedOptions(form, freshForm, function (box) {
        return holds(merged, box) !== holds(freshEntries, box);
      });
      takeFreshDayFields(form, freshForm);
      slots = dayFormSlots(form);
      lacksFields = false;
    }
    if (!lacksFields) {
      adoptShownDay(form, freshForm);
    }
    restoreDayFormEntries(form, merged);
    // What the server holds now outranks every answer still on its way.
    acceptDaySaveSequence(form, nextDaySaveSequence(form));
    setDayFormBase(form, inFormOrder(form, freshEntries.filter(function (entry) {
      var slot = slots[entry[0]];
      return !isDayFieldName(entry[0]) || (!!slot && (slot.text || slot.options.indexOf(entry[1]) !== -1));
    }).concat(baseEntries.filter(function (entry) {
      return !!slots[entry[0]] && !freshSlots[entry[0]];
    }))), dashboardRenderIsEmpty(freshForm));
    clearDashboardSaveNotice(form);
    return changedDayFieldNames(dashboardFormEntries(form), dayFormBaseEntries(form)).length > 0;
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

  // Only the last press is answered, and only with a day read after every save
  // the form knows to be stored: an older reading would put back what a later
  // save has replaced.
  function resolveDaySaveConflict(form, choice) {
    var press = form.__ovumcyConflictPress = (form.__ovumcyConflictPress || 0) + 1;
    var baseSequence = form.__ovumcyDayBaseSequence || 0;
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
      if (answer.reloading || form.__ovumcyConflictPress !== press) {
        return false;
      }
      if (!answer.refusal && (form.__ovumcyDayBaseSequence || 0) !== baseSequence) {
        return resolveDaySaveConflict(form, choice);
      }
      // Another account holds the session now, and the server sent none of its
      // day: no choice can be applied, and a retry would be refused too.
      if (answer.refusal) {
        noteDashboardRefreshAccountChanged(form, answer.refusal.text);
        return false;
      }
      fresh = text ? parseHTMLDocument(text).querySelector(selector) : null;
      // The day the page shows is the day the answer is about: a page left
      // open past midnight reads another day's form, and nothing is merged.
      if (!fresh || fresh.getAttribute("hx-put") !== form.getAttribute("hx-put")) {
        renderDaySaveUnreachable(form);
        return false;
      }
      // A save still unanswered can land after this choice and undo it. One more
      // save replaces it, even when nothing else is left to send.
      unsaved = applyDaySaveConflictChoice(form, fresh, choice) || openDaySaveWrites(form).length > 0;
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
      if (unsaved && (choice === "mine" || !dayEditorFormHoldsEdits(form))) {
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

    document.addEventListener(HTMX_EVENT.beforeRequest, holdDashboardEditsForClear);
    document.addEventListener(HTMX_EVENT.requestDone, releaseDashboardEditsAfterClear);
    document.addEventListener(HTMX_EVENT.configRequest, convertDaySaveToPatch);
    document.addEventListener(HTMX_EVENT.beforeRequest, issueHeldDayPatch);
    // After the held body is rebuilt, before the body is noted for a resend.
    document.addEventListener(HTMX_EVENT.beforeRequest, stampHtmxDayWrite);
    document.addEventListener(HTMX_EVENT.requestDone, forgetAnsweredDaySave);
    document.addEventListener(HTMX_EVENT.beforeRequest, rememberDaySaveInFlight);
    document.addEventListener(HTMX_EVENT.requestDone, promoteDaySaveBase);
    document.addEventListener(HTMX_EVENT.requestDone, forgetDaySaveInFlight);
    // Decides the prompt, sends nothing: the owner may yet stay.
    window.addEventListener("beforeunload", function (event) {
      var forms = daySaveFormsOwnedByUnloadGuard();
      for (var index = 0; index < forms.length; index++) {
        if (!takeLeaveAgreement(forms[index]) && (forms[index].__ovumcyDaySaveInFlight || dayEditorFormHoldsEdits(forms[index]))) {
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

  // The phone save bar floats over the journal's last controls, and its height
  // follows what it says (the positive-test outcome runs to several lines), so
  // the room the card reserves under them is the bar's measured height.
  function bindAutosaveBarRoom(root) {
    var card = root.querySelector(".dashboard-journal-card") || root.closest(".dashboard-journal-card");
    var bar = root.querySelector(".dashboard-autosave-bar");
    if (!card || !bar || bar.__ovumcyRoomObserved || typeof window.ResizeObserver !== "function") {
      return;
    }
    bar.__ovumcyRoomObserved = true;
    new window.ResizeObserver(function () {
      card.style.setProperty("--autosave-bar-room", Math.ceil(bar.getBoundingClientRect().height) + "px");
    }).observe(bar);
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

      bindAutosaveBarRoom(root);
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
    if (roots.length > 0) {
      bindSettingsDraftLeaveGuard();
    }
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
    if (forms.length > 0) {
      bindSettingsDraftLeaveGuard();
    }
  }

