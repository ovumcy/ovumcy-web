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

  // The guidance under the length sliders appears while a slider moves, so it is
  // spoken once the slider has rested, and only what has newly appeared: a hint
  // that stays shown from step to step is not said again. The nodes are read
  // when the time comes, so a hint shown and hidden on the way stays silent.
  var GUIDANCE_SETTLE_MS = 900;

  function shownGuidanceNodes(nodes) {
    return Array.prototype.filter.call(nodes, function (node) {
      return node && !node.hasAttribute("hidden");
    });
  }

  // The region is made here, ahead of the first hint: one that arrives together
  // with its text is not announced.
  function rememberShownGuidance(scope, nodes) {
    swapAnnouncer();
    scope.__ovumcyGuidanceHeard = shownGuidanceNodes(nodes);
  }

  function announceGuidanceWhenSettled(scope, nodes) {
    window.clearTimeout(scope.__ovumcyGuidanceTimer);
    scope.__ovumcyGuidanceTimer = window.setTimeout(function () {
      var heard = scope.__ovumcyGuidanceHeard || [];
      var shown = shownGuidanceNodes(nodes);
      var fresh = shown.filter(function (node) {
        return heard.indexOf(node) === -1;
      });
      scope.__ovumcyGuidanceHeard = shown;
      speakThroughPageRegion(fresh.map(function (node) {
        return String(node.textContent || "").replace(/\s+/g, " ").trim();
      }).join(" "));
    }, GUIDANCE_SETTLE_MS);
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

  // The language list is a native <details>, so it opens and submits with no
  // script; this only adds the dismissals a <details> lacks (Escape, outside click).
  function bindLanguageMenu() {
    var menu = document.querySelector("[data-language-menu]");
    if (!menu || menu.dataset.languageMenuBound === "1") {
      return;
    }
    menu.dataset.languageMenuBound = "1";

    document.addEventListener("click", function (event) {
      if (menu.open && !menu.contains(event.target)) {
        menu.open = false;
      }
    });
    menu.addEventListener("keydown", function (event) {
      if (event.key !== "Escape" || !menu.open) {
        return;
      }
      menu.open = false;
      var summary = menu.querySelector("summary");
      if (summary) {
        summary.focus();
      }
    });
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

