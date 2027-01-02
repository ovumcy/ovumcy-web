  var authEmailLocalPattern = /^[A-Za-z0-9.!#$%&'*+/=?^_`{|}~-]+$/;
  var authEmailDomainLabelPattern = /^[A-Za-z0-9-]+$/;

  function configureEmailField(input) {
    if (!input || input.type !== "email") {
      return;
    }

    input.removeAttribute("pattern");
    input.setAttribute("autocapitalize", "none");
    input.setAttribute("spellcheck", "false");
  }

  function isAuthEmailValueValid(value) {
    var normalized = String(value || "").trim();
    var atIndex;
    var localPart;
    var domainPart;
    var domainLabels;
    var index;
    var label;

    if (!normalized) {
      return true;
    }

    if (/[^\u0021-\u007E]/.test(normalized)) {
      return false;
    }

    atIndex = normalized.indexOf("@");
    if (atIndex <= 0 || atIndex !== normalized.lastIndexOf("@") || atIndex >= normalized.length - 1) {
      return false;
    }

    localPart = normalized.slice(0, atIndex);
    domainPart = normalized.slice(atIndex + 1);
    if (!authEmailLocalPattern.test(localPart)) {
      return false;
    }
    if (localPart.charAt(0) === "." || localPart.charAt(localPart.length - 1) === "." || localPart.indexOf("..") !== -1) {
      return false;
    }

    domainLabels = domainPart.split(".");
    if (domainLabels.length < 2) {
      return false;
    }

    for (index = 0; index < domainLabels.length; index++) {
      label = domainLabels[index];
      if (!label || !authEmailDomainLabelPattern.test(label)) {
        return false;
      }
      if (label.charAt(0) === "-" || label.charAt(label.length - 1) === "-") {
        return false;
      }
    }

    return true;
  }

  function updateFieldValidityMessage(input, requiredMessage, emailMessage) {
    if (!input || typeof input.setCustomValidity !== "function") {
      return;
    }

    input.setCustomValidity("");
    if (!input.validity) {
      return;
    }

    if (input.validity.valueMissing) {
      var checkboxMessage = input.type === "checkbox" && input.form && input.form.dataset
        ? input.form.dataset.requiredCheckboxMessage
        : "";
      input.setCustomValidity(checkboxMessage || requiredMessage);
      return;
    }
    if (input.type === "email" && (input.validity.typeMismatch || !isAuthEmailValueValid(input.value))) {
      input.setCustomValidity(emailMessage);
    }
  }

  function bindRequiredFieldValidation(form, requiredMessage, emailMessage) {
    if (!form) {
      return;
    }

    var fields = form.querySelectorAll("input[required]");
    for (var index = 0; index < fields.length; index++) {
      configureEmailField(fields[index]);
      fields[index].addEventListener("invalid", function () {
        updateFieldValidityMessage(this, requiredMessage, emailMessage);
      });
      fields[index].addEventListener("input", function () {
        this.setCustomValidity("");
      });
      fields[index].addEventListener("blur", function () {
        updateFieldValidityMessage(this, requiredMessage, emailMessage);
      });
    }
  }

  function bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage) {
    if (!form) {
      return;
    }

    bindRequiredFieldValidation(form, requiredMessage, emailMessage);

    form.addEventListener("input", function () {
      clearFormStatus(statusTarget);
      clearAuthServerError(form);
    });

    form.addEventListener("submit", function (event) {
      var invalidField;
      clearFormStatus(statusTarget);
      clearAuthServerError(form);

      invalidField = firstInvalidRequiredField(form, requiredMessage, emailMessage);
      if (!invalidField) {
        return;
      }

      event.preventDefault();
      moveFormStatusTarget(statusTarget, invalidField);
      renderFormStatusError(statusTarget, invalidField.validationMessage || requiredMessage);
      invalidField.focus();
    });
  }

  function renderFormStatusError(target, text) {
    if (!target) {
      return;
    }

    target.textContent = "";
    var block = document.createElement("div");
    block.className = "status-error";
    block.textContent = text;
    target.appendChild(block);
  }

  function statusAnchorForField(field) {
    if (!field) {
      return null;
    }

    if (typeof field.closest === "function") {
      // A checkbox sits inside its label row; an error placed beside the box
      // itself would split the box from its text.
      var wrapper = field.closest(".password-field, .remember-option");
      if (wrapper) {
        return wrapper;
      }
    }

    return field;
  }

  function moveFormStatusTarget(target, field) {
    if (!target || !field) {
      return;
    }

    var anchor = statusAnchorForField(field);
    if (!anchor || !anchor.parentNode || typeof anchor.insertAdjacentElement !== "function") {
      return;
    }

    anchor.insertAdjacentElement("afterend", target);
    tieFormStatus(target, field);
  }

  // The refusal stands beside the field for the eye; the field is marked and
  // described by it too, so the focus that lands there says what is wrong.
  function tieFormStatus(target, field) {
    untieFormStatus(target);
    if (!target.id) {
      target.id = (field.id || field.name || "field") + "-refusal";
    }
    field.setAttribute("aria-invalid", "true");
    field.setAttribute("aria-describedby", describedByWithout(field, target.id).concat(target.id).join(" "));
    target.__ovumcyRefusedField = field;
  }

  function untieFormStatus(target) {
    var field = target.__ovumcyRefusedField;
    if (!field) {
      return;
    }
    target.__ovumcyRefusedField = null;
    field.removeAttribute("aria-invalid");
    var rest = describedByWithout(field, target.id);
    if (rest.length) {
      field.setAttribute("aria-describedby", rest.join(" "));
      return;
    }
    field.removeAttribute("aria-describedby");
  }

  function describedByWithout(field, id) {
    return String(field.getAttribute("aria-describedby") || "").split(/\s+/).filter(function (part) {
      return part && part !== id;
    });
  }

  function clearFormStatus(target) {
    if (!target) {
      return;
    }
    target.textContent = "";
    untieFormStatus(target);
  }

  function clearAuthServerError(form) {
    if (!form || !form.parentNode) {
      return;
    }

    var serverError = form.parentNode.querySelector("[data-auth-server-error]");
    if (serverError) {
      serverError.remove();
    }
  }

  function firstInvalidRequiredField(form, requiredMessage, emailMessage) {
    if (!form || !form.querySelectorAll) {
      return null;
    }

    var fields = form.querySelectorAll("input[required]");
    for (var index = 0; index < fields.length; index++) {
      var field = fields[index];
      updateFieldValidityMessage(field, requiredMessage, emailMessage);
      if (typeof field.checkValidity === "function" && !field.checkValidity()) {
        return field;
      }
    }
    return null;
  }

  // The policy has no composition rule: the only client-side check is the
  // length minimum (code points, edge whitespace not counted). The
  // common-password and context-word rules are judged by the server, which
  // owns the list, and so is padding made of invisible characters.
  function passwordStrengthState(password) {
    var value = String(password || "");
    return {
      length: Array.from(value.trim()).length >= 8
    };
  }

  function isPasswordStrengthValid(password) {
    return passwordStrengthState(password).length;
  }

  function updatePasswordGuidance(guidanceRoot, password) {
    if (!guidanceRoot || !guidanceRoot.querySelectorAll) {
      return;
    }

    var state = passwordStrengthState(password);
    var items = guidanceRoot.querySelectorAll("[data-password-rule-item]");
    for (var index = 0; index < items.length; index++) {
      var item = items[index];
      var rule = String(item.getAttribute("data-password-rule-item") || "");
      var met = !!state[rule];
      item.setAttribute("data-met", met ? "true" : "false");
      item.classList.toggle("password-requirements-item-met", met);
      item.classList.toggle("password-requirements-item-pending", !met);
      var icon = item.querySelector("[data-password-rule-icon]");
      if (icon) {
        icon.textContent = met ? "✓" : "•";
      }
    }
  }

  function stopInvalidSubmit(event) {
    if (!event) {
      return;
    }

    event.preventDefault();
    if (typeof event.stopImmediatePropagation === "function") {
      event.stopImmediatePropagation();
      return;
    }
    if (typeof event.stopPropagation === "function") {
      event.stopPropagation();
    }
  }

  function passwordStrengthErrorMessage(passwordField, weakMessage) {
    var password = String(passwordField && passwordField.value || "");
    if (!password || isPasswordStrengthValid(password)) {
      return "";
    }
    return weakMessage;
  }

  function passwordMismatchErrorMessage(passwordField, confirmField, mismatchMessage) {
    var password = String(passwordField && passwordField.value || "");
    var confirm = String(confirmField && confirmField.value || "");
    if (!password || !confirm || password === confirm) {
      return "";
    }
    return mismatchMessage;
  }

  function bindPasswordFormValidation(options) {
    var form = options && options.form;
    var passwordField = options && options.passwordField;
    var confirmField = options && options.confirmField;
    if (!form || !passwordField || !confirmField) {
      return;
    }

    var requiredMessage = options.requiredMessage || "Please fill out this field.";
    var emailMessage = options.emailMessage || "Please enter a valid email address.";
    var mismatchMessage = options.mismatchMessage || "Passwords do not match.";
    var weakMessage = options.weakMessage || "Use a stronger password.";
    var statusTarget = options.statusTarget || null;
    var guidanceRoot = options.guidanceRoot || null;

    bindRequiredFieldValidation(form, requiredMessage, emailMessage);

    function clearValidationStatus() {
      clearFormStatus(statusTarget);
      clearAuthServerError(form);
    }

    function syncPasswordState() {
      updatePasswordGuidance(guidanceRoot, passwordField.value);
    }

    syncPasswordState();

    passwordField.addEventListener("input", function () {
      clearValidationStatus();
      syncPasswordState();
    });
    confirmField.addEventListener("input", clearValidationStatus);
    form.addEventListener("input", function () {
      clearValidationStatus();
    });

    form.addEventListener("submit", function (event) {
      var invalidField;
      var weakPasswordError;
      var mismatchError;

      clearValidationStatus();
      syncPasswordState();

      invalidField = firstInvalidRequiredField(form, requiredMessage, emailMessage);
      if (invalidField) {
        stopInvalidSubmit(event);
        moveFormStatusTarget(statusTarget, invalidField);
        renderFormStatusError(statusTarget, invalidField.validationMessage || requiredMessage);
        invalidField.focus();
        return;
      }

      weakPasswordError = passwordStrengthErrorMessage(passwordField, weakMessage);
      if (weakPasswordError) {
        stopInvalidSubmit(event);
        moveFormStatusTarget(statusTarget, passwordField);
        renderFormStatusError(statusTarget, weakPasswordError);
        focusLoginPasswordField(passwordField);
        return;
      }

      mismatchError = passwordMismatchErrorMessage(passwordField, confirmField, mismatchMessage);
      if (!mismatchError) {
        return;
      }

      stopInvalidSubmit(event);
      moveFormStatusTarget(statusTarget, confirmField);
      renderFormStatusError(statusTarget, mismatchError);
      focusLoginPasswordField(confirmField);
    }, true);
  }

  function initLoginValidation() {
    var form = document.getElementById("login-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var statusTarget = document.getElementById("login-client-status");
    bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage);
  }

  function initForgotPasswordValidation() {
    var form = document.getElementById("forgot-password-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var statusTarget = document.getElementById("forgot-password-client-status");
    bindSimpleRequiredFormValidation(form, statusTarget, requiredMessage, emailMessage);
  }

  function initRegisterValidation() {
    var form = document.getElementById("register-form");
    if (!form) {
      return;
    }

    var requiredMessage = form.getAttribute("data-required-message") || "Please fill out this field.";
    var emailMessage = form.getAttribute("data-email-message") || "Please enter a valid email address.";
    var mismatchMessage = form.getAttribute("data-password-mismatch-message") || "Passwords do not match.";
    var weakMessage = form.getAttribute("data-weak-password-message") || "Use a stronger password.";

    var passwordField = document.getElementById("register-password");
    var confirmField = document.getElementById("register-confirm-password");
    if (!passwordField || !confirmField) {
      return;
    }

    var statusTarget = document.getElementById("register-client-status");
    bindPasswordFormValidation({
      form: form,
      passwordField: passwordField,
      confirmField: confirmField,
      statusTarget: statusTarget,
      guidanceRoot: form.querySelector("[data-password-guidance]"),
      requiredMessage: requiredMessage,
      emailMessage: emailMessage,
      mismatchMessage: mismatchMessage,
      weakMessage: weakMessage
    });
  }

  function initSettingsPasswordValidation() {
    var form = document.getElementById("settings-change-password-form");
    if (!form) {
      return;
    }

    var passwordField = document.getElementById("settings-new-password");
    var confirmField = document.getElementById("settings-confirm-password");
    if (!passwordField || !confirmField) {
      return;
    }

    bindPasswordFormValidation({
      form: form,
      passwordField: passwordField,
      confirmField: confirmField,
      statusTarget: document.getElementById("settings-change-password-status"),
      guidanceRoot: form.querySelector("[data-password-guidance]"),
      requiredMessage: form.getAttribute("data-required-message") || "Please fill out this field.",
      mismatchMessage: form.getAttribute("data-password-mismatch-message") || "Passwords do not match.",
      weakMessage: form.getAttribute("data-weak-password-message") || "Use a stronger password."
    });
    bindSingleNativeSubmit(form);
  }

  // A second native submit of the local-password step-up would start a second
  // step-up after the first already spent the recovery code, and lose the
  // session to the version the first one advanced. Registered after the
  // validation listener, so a submit validation refused does not lock the form;
  // a page restored from the back-forward cache is unlocked again.
  function bindSingleNativeSubmit(form) {
    form.addEventListener("submit", function (event) {
      if (event.defaultPrevented) {
        return;
      }
      if (form.getAttribute("data-submitting") === "true") {
        event.preventDefault();
        return;
      }
      form.setAttribute("data-submitting", "true");
      form.setAttribute("aria-busy", "true");
    });
    window.addEventListener("pageshow", function () {
      form.removeAttribute("data-submitting");
      form.removeAttribute("aria-busy");
    });
  }

  // Ending one device replaces this browser's own session, so a second submit
  // would arrive on the session the first one ended and be refused. The lock is
  // the whole section's: the form of another device carries the same session.
  function initDeviceSignOutForms() {
    var section = document.querySelector("[data-settings-sessions]");
    if (section) {
      bindSingleNativeSubmit(section);
    }
  }

  function isTruthyDataValue(raw) {
    var normalized = String(raw || "").trim().toLowerCase();
    return normalized === "1" || normalized === "true" || normalized === "yes";
  }

  function focusLoginPasswordField(input) {
    if (!input || typeof input.focus !== "function") {
      return;
    }
    input.focus();

    if (typeof input.setSelectionRange !== "function") {
      return;
    }
    var end = String(input.value || "").length;
    input.setSelectionRange(end, end);
  }

  function initLoginErrorFocus() {
    var form = document.getElementById("login-form");
    if (!form) {
      return;
    }

    var passwordField = document.getElementById("login-password");
    if (!passwordField) {
      return;
    }

    var hasError = isTruthyDataValue(form.getAttribute("data-login-has-error"));

    if (!hasError) {
      return;
    }

    focusLoginPasswordField(passwordField);
  }

  function initResetPasswordValidation() {
    var form = document.getElementById("reset-password-form");
    if (!form) {
      return;
    }

    form.addEventListener("input", function () {
      clearAuthServerError(form);
    });
  }
