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

  // Display only: the groups are spans whose text joins back to the exact
  // code, so the element's text (the copy and download source) never changes.
  function groupRecoveryCode(node) {
    var code = getRecoveryCodeText({ code: node });
    if (!code || node.dataset.recoveryCodeGrouped === "1") {
      return;
    }
    var parts = code.split("-");
    node.textContent = "";
    // Each group carries the separator after it, so a narrow line breaks
    // after a dash, never before one.
    for (var index = 0; index < parts.length; index++) {
      var unit = document.createElement("span");
      unit.className = "recovery-code-unit";
      var group = document.createElement("span");
      group.className = "recovery-code-group";
      group.textContent = parts[index];
      group.setAttribute("data-recovery-code-mask", "•".repeat(parts[index].length));
      unit.appendChild(group);
      if (index < parts.length - 1) {
        var separator = document.createElement("span");
        separator.className = "recovery-code-sep";
        separator.textContent = "-";
        unit.appendChild(separator);
      }
      node.appendChild(unit);
    }
    if (node.textContent !== code) {
      node.textContent = code;
      return;
    }
    node.dataset.recoveryCodeGrouped = "1";
  }

  function setRecoveryCodeMasked(root, masked) {
    var node = root.querySelector("[data-recovery-code-groups]");
    var toggle = root.querySelector("[data-recovery-code-mask-toggle]");
    if (!node || !toggle || node.dataset.recoveryCodeGrouped !== "1") {
      return;
    }
    if (masked) {
      node.setAttribute("data-recovery-code-masked", "");
    } else {
      node.removeAttribute("data-recovery-code-masked");
    }
    toggle.setAttribute("aria-label", String(toggle.getAttribute(masked ? "data-show-label" : "data-hide-label") || ""));
  }

  // Without PUBLIC_BASE_URL the server reveals the path alone, since a Host
  // header may lie. The address this page was opened at is the owner's own.
  function completeCalendarFeedLink() {
    var node = document.querySelector("[data-calendar-feed-no-host]");
    var note = document.querySelector("[data-calendar-feed-host-note]");
    var path = node ? String(node.textContent || "").trim() : "";
    if (path.charAt(0) !== "/") {
      return;
    }
    node.textContent = window.location.origin + path;
    node.removeAttribute("data-calendar-feed-no-host");
    if (note) {
      note.hidden = true;
    }
  }

  function bindRecoveryCodeTools() {
    var roots = document.querySelectorAll("[data-recovery-code-tools]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      if (root.dataset.recoveryCodeBound !== "1") {
        root.dataset.recoveryCodeBound = "1";

        var groupsNode = root.querySelector("[data-recovery-code-groups]");
        // The toggle is drawn only under :root[data-scripted]; without it a
        // mask would hide a one-time code with no way to show it.
        if (groupsNode) {
          groupRecoveryCode(groupsNode);
          if (document.documentElement.hasAttribute("data-scripted")) {
            setRecoveryCodeMasked(root, true);
          }
        }

        root.addEventListener("click", function (event) {
          var maskToggle = closestFromEvent(event, "[data-recovery-code-mask-toggle]");
          if (maskToggle && this.contains(maskToggle)) {
            var masked = !!this.querySelector("[data-recovery-code-masked]");
            setRecoveryCodeMasked(this, !masked);
            return;
          }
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

