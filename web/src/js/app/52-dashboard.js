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
    if (typeof selectSettingsSectionFor === "function") {
      selectSettingsSectionFor(target);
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

  // The cycle-map row of a ring-only card: opens the ribbon and its key for
  // this visit by a root attribute the stylesheet reads. Nothing is stored;
  // the viewer's view choice stays what it was. Delegated, so the row needs no
  // rebinding when the card's blocks are swapped.
  function bindCycleMapToggle() {
    if (!document.body || document.body.dataset.cycleMapToggleBound === "1") {
      return;
    }
    document.body.dataset.cycleMapToggleBound = "1";

    document.addEventListener("click", function (event) {
      var toggle = closestFromEvent(event, "[data-dashboard-cycle-map-toggle]");
      if (!toggle) {
        return;
      }
      var root = document.documentElement;
      var open = !root.hasAttribute("data-cycle-map-open");
      if (open) {
        root.setAttribute("data-cycle-map-open", "");
      } else {
        root.removeAttribute("data-cycle-map-open");
      }
      toggle.setAttribute("aria-expanded", open ? "true" : "false");
    });

    // A swapped-in card renders the row collapsed; the open state lives on the root.
    document.addEventListener(HTMX_EVENT.afterSwap, function () {
      var expanded = document.documentElement.hasAttribute("data-cycle-map-open") ? "true" : "false";
      var toggles = document.querySelectorAll("[data-dashboard-cycle-map-toggle]");
      for (var i = 0; i < toggles.length; i++) {
        toggles[i].setAttribute("aria-expanded", expanded);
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

