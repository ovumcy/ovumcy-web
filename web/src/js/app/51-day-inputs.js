  function syncBinaryToggleState(toggle) {
    if (!toggle || !toggle.querySelector) {
      return;
    }

    var input = toggle.querySelector("[data-binary-toggle-input]");
    var active = !!(input && input.checked);

    toggle.setAttribute("data-active", active ? "true" : "false");
  }

  function bindBinaryToggles(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var toggles = scope.querySelectorAll("[data-binary-toggle]");

    for (var index = 0; index < toggles.length; index++) {
      var toggle = toggles[index];
      var input = toggle.querySelector("[data-binary-toggle-input]");
      if (!input) {
        continue;
      }

      if (toggle.dataset.binaryToggleBound !== "1") {
        toggle.dataset.binaryToggleBound = "1";
        (function (currentToggle, currentInput) {
          currentInput.addEventListener("change", function () {
            syncBinaryToggleState(currentToggle);
          });
        })(toggle, input);
      }

      syncBinaryToggleState(toggle);
    }
  }

  // The avoid-pregnancy warning follows the checked usage_goal radio of its
  // scope. The server already renders it shown or hidden for the saved goal, so
  // the page is right without this script; this keeps it in step while the
  // choice changes before a save, after a draft reset, and when a skip clears it.
  function syncUsageGoalWarning(scope) {
    if (!scope || !scope.querySelector) {
      return;
    }

    var warning = scope.querySelector("[data-usage-goal-avoid-warning]");
    var checked = scope.querySelector("input[name='usage_goal']:checked");
    setNodeHidden(warning, !checked || checked.value !== "avoid_pregnancy");
  }

  function bindUsageGoalWarnings(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var scopes = [];
    if (scope.matches && scope.matches("[data-usage-goal-warning-scope]")) {
      scopes.push(scope);
    }
    var nested = scope.querySelectorAll("[data-usage-goal-warning-scope]");
    for (var nestedIndex = 0; nestedIndex < nested.length; nestedIndex++) {
      scopes.push(nested[nestedIndex]);
    }

    for (var index = 0; index < scopes.length; index++) {
      var current = scopes[index];
      if (current.dataset.usageGoalWarningBound !== "1") {
        current.dataset.usageGoalWarningBound = "1";
        current.addEventListener("change", function (event) {
          if (event.target && event.target.matches && event.target.matches("input[name='usage_goal']")) {
            syncUsageGoalWarning(this);
          }
        });
      }

      syncUsageGoalWarning(current);
    }
  }

  function syncSymptomNameCounter(field) {
    if (!field || !field.querySelector) {
      return;
    }

    var input = field.querySelector("[data-symptom-name-input]");
    var counter = field.querySelector("[data-symptom-name-count]");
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

  function bindSymptomNameCounters(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var fields = scope.querySelectorAll("[data-symptom-name-count]");

    for (var index = 0; index < fields.length; index++) {
      var counter = fields[index];
      var field = typeof counter.closest === "function" ? counter.closest(".settings-symptom-name-field") : null;
      if (!field) {
        continue;
      }

      var input = field.querySelector("[data-symptom-name-input]");
      if (!input) {
        continue;
      }

      if (input.dataset.symptomNameCounterBound !== "1") {
        input.dataset.symptomNameCounterBound = "1";
        input.addEventListener("input", function () {
          var ownerField = typeof this.closest === "function" ? this.closest(".settings-symptom-name-field") : null;
          syncSymptomNameCounter(ownerField);
        });
      }

      syncSymptomNameCounter(field);
    }
  }

  // Removing a saved pregnancy-test result is a button after the radiogroup,
  // not a third radio: the group keeps exactly two results and announces them
  // as two. The button does what the radio used to do — move the hidden "none"
  // carrier — and then fires one change event from that carrier, which is the
  // single signal both day forms already listen to: the dashboard marks itself
  // dirty and autosaves, the calendar editor simply carries the new value into
  // its explicit Save. Nothing here is keyed on which form it sits in.
  function syncPregnancyTestField(field, recorded) {
    var remove = field.querySelector("[data-pregnancy-test-remove]");
    field.setAttribute("data-pregnancy-test-state", recorded ? "recorded" : "absent");
    var empty = field.querySelector("[data-pregnancy-test-empty]");
    if (remove) {
      setNodeHidden(remove, !recorded);
    }
    if (empty) {
      setNodeHidden(empty, recorded);
    }
  }

  function clearPregnancyTestResult(field) {
    var radios = field.querySelectorAll("input[name='pregnancy_test']");
    var carrier = field.querySelector("[data-pregnancy-test-unset]");

    for (var index = 0; index < radios.length; index++) {
      radios[index].checked = false;
    }
    if (!carrier) {
      return;
    }
    carrier.checked = true;
    syncPregnancyTestField(field, false);
    // The button the owner just pressed is now hidden, and focus on a hidden
    // control falls back to the page body. It lands on the first result: the
    // control the removal hands the field back to.
    restoreFocus(radios[0], false);
    carrier.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function bindPregnancyTestFields(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var fields = scope.querySelectorAll("[data-pregnancy-test]");

    for (var index = 0; index < fields.length; index++) {
      var field = fields[index];
      if (field.dataset.pregnancyTestBound === "1") {
        continue;
      }
      field.dataset.pregnancyTestBound = "1";

      field.addEventListener("click", function (event) {
        var button = closestFromEvent(event, "[data-pregnancy-test-remove]");
        if (!button || !this.contains(button)) {
          return;
        }
        clearPregnancyTestResult(this);
      });

      // Picking a result again after a removal must offer the way back out
      // once more, or the removal turns the control into a one-way door until
      // the next page load.
      field.addEventListener("change", function (event) {
        var radio = event.target;
        if (!radio || radio.name !== "pregnancy_test" || !radio.checked) {
          return;
        }
        syncPregnancyTestField(this, radio.value !== "none");
      });
    }
  }

  function temperatureInputMaxLength(input) {
    var maxText = String(input.getAttribute("data-temperature-max") || "").trim();
    return Math.max(maxText.length, 5);
  }

  function normalizeTemperatureInputText(raw, maxLength) {
    var source = String(raw || "").replace(",", ".");
    var normalized = "";
    var dotSeen = false;

    for (var index = 0; index < source.length; index++) {
      var char = source.charAt(index);
      if (char >= "0" && char <= "9") {
        normalized += char;
        continue;
      }
      if (char === "." && !dotSeen) {
        if (!normalized) {
          normalized = "0";
        }
        normalized += ".";
        dotSeen = true;
      }
    }

    if (dotSeen) {
      var parts = normalized.split(".");
      normalized = parts[0] + "." + String(parts[1] || "").slice(0, 2);
    }

    if (isFinite(maxLength) && maxLength > 0 && normalized.length > maxLength) {
      normalized = normalized.slice(0, maxLength);
    }

    return normalized;
  }

  // The field shows the language's own decimal separator (the server renders
  // 98,6 for a Russian page); parsing and range checks run on the dotted form.
  function temperatureInputSeparator(input) {
    return input.getAttribute("data-temperature-separator") === "," ? "," : ".";
  }

  function formatTemperatureNumber(value, separator) {
    var text = value.toFixed(2);
    if (text.indexOf(".") !== -1) {
      text = text.replace(/0+$/, "").replace(/\.$/, "");
    }
    return text.replace(".", separator);
  }

  function parseTemperatureNumber(raw) {
    var value = Number(raw);
    return isFinite(value) ? value : NaN;
  }

  function syncTemperatureInput(input, finalize) {
    if (!input) {
      return true;
    }

    var maxLength = temperatureInputMaxLength(input);
    var raw = String(input.value || "");
    var separator = temperatureInputSeparator(input);
    var canonical = normalizeTemperatureInputText(raw, maxLength);
    var sanitized = canonical.replace(".", separator);
    var minValue = Number(input.getAttribute("data-temperature-min"));
    var maxValue = Number(input.getAttribute("data-temperature-max"));
    var errorMessage = String(input.getAttribute("data-temperature-range-error") || "");
    var numeric = parseTemperatureNumber(canonical);

    if (sanitized !== raw) {
      input.value = sanitized;
    }

    if (!sanitized) {
      input.dataset.temperatureLastValid = "";
      input.setCustomValidity("");
      input.removeAttribute("aria-invalid");
      return true;
    }

    if (isFinite(numeric) && (!isFinite(maxValue) || numeric <= maxValue)) {
      input.dataset.temperatureLastValid = sanitized;
      input.setAttribute("aria-invalid", "false");
    } else if (sanitized) {
      input.removeAttribute("aria-invalid");
    }

    if (!finalize) {
      input.setCustomValidity("");
      input.removeAttribute("aria-invalid");
      return true;
    }

    if (!isFinite(numeric) || (isFinite(minValue) && numeric < minValue) || (isFinite(maxValue) && numeric > maxValue)) {
      input.setCustomValidity(errorMessage);
      input.setAttribute("aria-invalid", "true");
      return false;
    }

    input.value = formatTemperatureNumber(numeric, separator);
    input.dataset.temperatureLastValid = input.value;
    input.setCustomValidity("");
    input.setAttribute("aria-invalid", "false");
    return true;
  }

  function finalizeTemperatureInput(input, reveal) {
    var valid = syncTemperatureInput(input, true);
    if (!valid && reveal && typeof input.reportValidity === "function") {
      input.reportValidity();
    }
    return valid;
  }

  function validateTemperatureInputs(form, reveal) {
    if (!form || !form.querySelectorAll) {
      return true;
    }

    var inputs = form.querySelectorAll("[data-temperature-input]");
    var firstInvalid = null;
    var shouldReveal = reveal !== false;

    for (var index = 0; index < inputs.length; index++) {
      var input = inputs[index];
      if (!syncTemperatureInput(input, true) && !firstInvalid) {
        firstInvalid = input;
      }
    }

    if (!firstInvalid) {
      return true;
    }

    if (shouldReveal && typeof firstInvalid.reportValidity === "function") {
      firstInvalid.reportValidity();
    }
    return false;
  }

  // The server stores the reading's exclusion and measurement details only
  // beside a reading, so a value saved before the reading would be stored empty
  // while the field still showed it. They wait for a reading; clearing the
  // reading clears them.
  function syncBBTReadingDependents(input) {
    var fieldset = input && input.closest ? input.closest("fieldset") : null;
    var dependents = fieldset
      ? fieldset.querySelectorAll("[data-bbt-excluded-toggle], [data-bbt-details] input, [data-bbt-details] select")
      : [];
    var empty = String(input.value || "").trim() === "";
    for (var index = 0; index < dependents.length; index++) {
      var field = dependents[index];
      field.disabled = empty;
      if (!empty) {
        continue;
      }
      if (field.type === "checkbox") {
        field.checked = false;
      } else {
        field.value = "";
      }
    }
  }

  function bindTemperatureInputs(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var inputs = scope.querySelectorAll("[data-temperature-input]");

    for (var index = 0; index < inputs.length; index++) {
      var input = inputs[index];
      var form = input.form;

      if (!input.getAttribute("maxlength")) {
        input.setAttribute("maxlength", String(temperatureInputMaxLength(input)));
      }

      if (input.dataset.temperatureInputBound !== "1") {
        input.dataset.temperatureInputBound = "1";

        input.addEventListener("input", function () {
          syncTemperatureInput(this, false);
          syncBBTReadingDependents(this);
        });

        input.addEventListener("blur", function () {
          finalizeTemperatureInput(this, true);
        });

        input.addEventListener("change", function () {
          finalizeTemperatureInput(this, true);
        });
      }

      if (form && form.dataset.temperatureInputsBound !== "1") {
        form.dataset.temperatureInputsBound = "1";
        // htmx sends from its own listener on this form and ignores a cancelled
        // submit, so the refusal comes first, in the capture phase, and ends it.
        form.addEventListener("submit", function (event) {
          if (!validateTemperatureInputs(this, true)) {
            stopInvalidSubmit(event);
          }
        }, true);
      }

      syncTemperatureInput(input, false);
      syncBBTReadingDependents(input);
    }
  }

