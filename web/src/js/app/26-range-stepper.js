  // The −/+ buttons beside a native range. Each button names its range by id
  // (data-range-step-target) and moves it one step through stepUp/stepDown, so
  // the input's own min, max and step stay the only bounds. The moved value is
  // announced to the page exactly as a drag would be — an input and a change
  // event — so every listener that keeps a readout, a warning or a draft in
  // sync with the range needs nothing new. A button at its bound reads
  // aria-disabled rather than disabled, so the focus it holds is not dropped.
  function rangeStepperTarget(button) {
    var targetID = button ? String(button.getAttribute("data-range-step-target") || "") : "";
    if (!targetID) {
      return null;
    }
    var input = document.getElementById(targetID);
    return input && input.type === "range" ? input : null;
  }

  function rangeStepperAtBound(input, direction) {
    var value = Number(input.value);
    if (direction < 0) {
      return value <= (input.min !== "" ? Number(input.min) : 0);
    }
    return value >= (input.max !== "" ? Number(input.max) : 100);
  }

  function syncRangeStepperButtons(scope) {
    var root = scope && scope.querySelectorAll ? scope : document;
    var buttons = root.querySelectorAll("[data-range-step]");
    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      var input = rangeStepperTarget(button);
      if (!input) {
        continue;
      }
      var direction = Number(button.getAttribute("data-range-step")) < 0 ? -1 : 1;
      if (input.disabled || rangeStepperAtBound(input, direction)) {
        button.setAttribute("aria-disabled", "true");
      } else {
        button.removeAttribute("aria-disabled");
      }
    }
  }

  function stepRangeFromButton(button) {
    var input = rangeStepperTarget(button);
    if (!input || input.disabled || button.getAttribute("aria-disabled") === "true") {
      return;
    }
    var direction = Number(button.getAttribute("data-range-step")) < 0 ? -1 : 1;
    if (rangeStepperAtBound(input, direction)) {
      return;
    }
    var start = input.value;
    if (direction < 0) {
      input.stepDown();
    } else {
      input.stepUp();
    }
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new Event("change", { bubbles: true }));
    // A listener may clamp the value back (onboarding's cycle guidance caps
    // the period): a step that moved nothing leaves its button at a bound.
    if (input.value === start) {
      button.setAttribute("aria-disabled", "true");
    }
  }

  function initRangeSteppers() {
    syncRangeStepperButtons(document);
    document.addEventListener("click", function (event) {
      var button = closestFromEvent(event, "[data-range-step]");
      if (button) {
        stepRangeFromButton(button);
      }
    });
    document.addEventListener("input", function (event) {
      if (event.target && event.target.type === "range") {
        syncRangeStepperButtons(document);
      }
    });
    document.addEventListener(HTMX_EVENT.afterSwap, function (event) {
      syncRangeStepperButtons(htmxDetail(event).target || document);
    });
  }
