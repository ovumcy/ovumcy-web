  function normalizeOnboardingStep(rawStep) {
    return clampInteger(rawStep, 1, 1, 2);
  }

  function clearOnboardingStatus(state, stepKey) {
    var status = state.statusTargets[stepKey];
    if (status) {
      status.textContent = "";
    }
    if (stepKey === "1") {
      renderOnboardingStartDateError(state, "");
    }
  }

  // The date error sits under the picker it is about and describes that group;
  // the step's status line is below the skip link, out of sight on a phone.
  function renderOnboardingStartDateError(state, text) {
    var node = state.startDateError;
    if (!node) {
      return;
    }
    node.textContent = text;
    node.hidden = !text;
    if (state.picker) {
      if (text) {
        state.picker.setAttribute("aria-describedby", node.id);
      } else {
        state.picker.removeAttribute("aria-describedby");
      }
    }
  }

  function onboardingStepOneRefusal(state, submitter) {
    var skip = !!(submitter && submitter.matches && submitter.matches("[data-onboarding-skip-start]"));
    return skip ? "" : validateOnboardingStartDate(state);
  }

  function clearAllOnboardingStatuses(state) {
    clearOnboardingStatus(state, "1");
    clearOnboardingStatus(state, "2");
  }

  function syncOnboardingURL(state) {
    if (!window.history || typeof window.history.replaceState !== "function") {
      return;
    }

    try {
      var currentURL = new URL(window.location.href);
      if (state.step > 1) {
        currentURL.searchParams.set("step", String(state.step));
      } else {
        currentURL.searchParams.delete("step");
      }
      var nextPath = currentURL.pathname + currentURL.search + currentURL.hash;
      if (nextPath !== (window.location.pathname + window.location.search + window.location.hash)) {
        window.history.replaceState({}, "", nextPath);
      }
    } catch {
      // Ignore malformed URLs and keep current location unchanged.
    }
  }

  function onboardingMonthKey(value) {
    return String(value.getFullYear()) + "-" + String(value.getMonth() + 1).padStart(2, "0");
  }

  function onboardingMonthStart(value) {
    return new Date(value.getFullYear(), value.getMonth(), 1);
  }

  function onboardingMonthOffset(value, months) {
    return new Date(value.getFullYear(), value.getMonth() + months, 1);
  }

  function onboardingMonthAllowed(state, month) {
    if (!state.minDate || !state.maxDate) {
      return false;
    }
    return month >= onboardingMonthStart(state.minDate) && month <= onboardingMonthStart(state.maxDate);
  }

  function clampOnboardingMonth(state, month) {
    if (!state.minDate || !state.maxDate) {
      return month;
    }
    if (month < onboardingMonthStart(state.minDate)) {
      return onboardingMonthStart(state.minDate);
    }
    if (month > onboardingMonthStart(state.maxDate)) {
      return onboardingMonthStart(state.maxDate);
    }
    return month;
  }

  function onboardingDateAllowed(state, value) {
    if (!value || !state.minDate || !state.maxDate) {
      return false;
    }
    return value >= state.minDate && value <= state.maxDate;
  }

  function renderOnboardingWeekdays(state) {
    // The server renders the header from the catalogue in the week order the
    // account will get; this is the fallback for a page without it.
    if (!state.weekdaysContainer || state.weekdaysContainer.children.length === 7) {
      return;
    }

    state.weekdaysContainer.textContent = "";
    for (var weekday = 0; weekday < 7; weekday++) {
      // Jan 1 2023 was a Sunday, so 1 + weekday is Sunday-first; adding the
      // shift rotates the first column to Monday for a Monday-first owner.
      var sample = new Date(2023, 0, 1 + weekday + state.weekStartShift);
      var cell = document.createElement("span");
      cell.textContent = state.weekdayFormatter.format(sample);
      state.weekdaysContainer.appendChild(cell);
    }
  }

  function renderOnboardingDayOptions(state) {
    var container = state.dayOptionsContainer;
    if (!container || !state.visibleMonth) {
      return;
    }

    var active = document.activeElement;
    var focusedValue = active && container.contains(active) && active.hasAttribute("data-onboarding-day-value")
      ? active.getAttribute("data-onboarding-day-value")
      : "";

    container.textContent = "";

    var year = state.visibleMonth.getFullYear();
    var month = state.visibleMonth.getMonth();
    // Leading blanks before day 1: the day-of-week index inside the owner's week.
    var firstWeekday = (new Date(year, month, 1).getDay() + 7 - state.weekStartShift) % 7;
    var daysInMonth = new Date(year, month + 1, 0).getDate();

    for (var blank = 0; blank < firstWeekday; blank++) {
      var placeholder = document.createElement("span");
      placeholder.className = "onboarding-day-blank";
      placeholder.setAttribute("aria-hidden", "true");
      container.appendChild(placeholder);
    }

    for (var day = 1; day <= daysInMonth; day++) {
      var dayDate = new Date(year, month, day);
      var value = formatDateValue(dayDate);
      var button = document.createElement("button");

      button.type = "button";
      button.className = "onboarding-day-cell";
      button.textContent = String(day);
      button.setAttribute("data-onboarding-day-option", "true");
      button.setAttribute("data-onboarding-day-value", value);
      button.setAttribute("aria-label", state.dayNameFormatter.format(dayDate));

      if (!onboardingDateAllowed(state, dayDate)) {
        // A period cannot start in the future, and the server accepts nothing
        // older than the window it published, so both edges are inert here.
        button.disabled = true;
        button.classList.add("onboarding-day-cell-disabled");
        button.setAttribute("aria-pressed", "false");
      } else {
        button.setAttribute("aria-pressed", state.selectedDate === value ? "true" : "false");
        if (state.selectedDate === value) {
          button.classList.add("onboarding-day-cell-selected");
        }
        if (state.maxDate && value === formatDateValue(state.maxDate)) {
          button.classList.add("onboarding-day-cell-today");
        }
      }

      container.appendChild(button);
    }

    syncOnboardingDayTabStop(state, focusedValue);
  }

  function onboardingDayButton(container, value) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) {
      return null;
    }
    var button = container.querySelector('button[data-onboarding-day-value="' + value + '"]');
    return button && !button.disabled ? button : null;
  }

  // The month is one Tab stop: the day the arrow keys last reached, else the
  // selected day, else today (the latest day allowed), else the first open
  // day. A render replaces every button (a selection, a month change, every
  // htmx swap), so focus that was on a day is put back on the new stop.
  function syncOnboardingDayTabStop(state, focusedValue) {
    var container = state.dayOptionsContainer;
    var buttons = container.querySelectorAll("button[data-onboarding-day-option]");
    var stop = onboardingDayButton(container, state.focusDay || "") ||
      onboardingDayButton(container, state.selectedDate) ||
      (state.maxDate ? onboardingDayButton(container, formatDateValue(state.maxDate)) : null) ||
      firstEnabledDayButton(buttons);
    syncDayGridTabStop(buttons, stop);
    if (focusedValue && stop) {
      stop.focus();
    }
  }

  function moveOnboardingDayFocus(state, from, step) {
    var buttons = state.dayOptionsContainer.querySelectorAll("button[data-onboarding-day-option]");
    var target = dayGridArrowTarget(buttons, from, step);
    if (target) {
      state.focusDay = target.getAttribute("data-onboarding-day-value");
      syncDayGridTabStop(buttons, target);
      target.focus();
    }
  }

  function parseMonthNames(raw) {
    try {
      var names = JSON.parse(String(raw || ""));
      if (Array.isArray(names) && names.length === 12) {
        return names.map(String);
      }
    } catch {
      return null;
    }
    return null;
  }

  // The catalogue's standalone month name and the year ("Декабрь 2026"), not
  // Intl's running-text form ("декабрь 2026 г.").
  function onboardingMonthTitle(state, month) {
    if (state.monthNames) {
      return state.monthNames[month.getMonth()] + " " + month.getFullYear();
    }
    return state.monthFormatter.format(month);
  }

  function syncOnboardingMonthNav(state) {
    if (state.monthTitle && state.visibleMonth) {
      state.monthTitle.textContent = onboardingMonthTitle(state, state.visibleMonth);
    }
    if (state.picker && state.visibleMonth) {
      state.picker.setAttribute("data-onboarding-visible-month", onboardingMonthKey(state.visibleMonth));
    }
    if (state.previousMonthButton) {
      state.previousMonthButton.disabled = !state.visibleMonth
        || !onboardingMonthAllowed(state, onboardingMonthOffset(state.visibleMonth, -1));
    }
    if (state.nextMonthButton) {
      state.nextMonthButton.disabled = !state.visibleMonth
        || !onboardingMonthAllowed(state, onboardingMonthOffset(state.visibleMonth, 1));
    }
  }

  function syncOnboardingShortcuts(state) {
    for (var index = 0; index < state.shortcutButtons.length; index++) {
      var button = state.shortcutButtons[index];
      var shortcutDate = onboardingShortcutDate(state, button.getAttribute("data-onboarding-shortcut"));
      button.disabled = !onboardingDateAllowed(state, shortcutDate);
      button.setAttribute(
        "aria-pressed",
        shortcutDate && state.selectedDate === formatDateValue(shortcutDate) ? "true" : "false"
      );
    }
  }

  function onboardingShortcutDate(state, shortcut) {
    if (!state.maxDate) {
      return null;
    }
    if (shortcut === "today") {
      return new Date(state.maxDate);
    }
    if (shortcut === "yesterday") {
      var yesterday = new Date(state.maxDate);
      yesterday.setDate(yesterday.getDate() - 1);
      return yesterday;
    }
    return null;
  }

  function syncOnboardingSelectedReadout(state) {
    if (!state.selectedReadout) {
      return;
    }

    var row = state.selectedReadout.closest("[data-onboarding-selected-row]");
    var selected = parseDateValue(state.selectedDate);
    if (!selected) {
      state.selectedReadout.textContent = "";
      if (row) {
        row.hidden = true;
      }
      return;
    }
    state.selectedReadout.textContent = formatSelectedReadoutDate(state.dayNameFormatter, selected);
    if (row) {
      row.hidden = false;
    }
  }

  // The readout is a short value beside its label, so the year's trailing
  // literal ("г." in Russian) is dropped; the day buttons keep the full form.
  function formatSelectedReadoutDate(formatter, date) {
    if (typeof formatter.formatToParts !== "function") {
      return formatter.format(date);
    }
    var parts = formatter.formatToParts(date);
    var yearIndex = -1;
    for (var i = 0; i < parts.length; i++) {
      if (parts[i].type === "year") {
        yearIndex = i;
      }
    }
    if (yearIndex < 0) {
      return formatter.format(date);
    }
    var text = "";
    for (var j = 0; j < parts.length; j++) {
      if (j > yearIndex && parts[j].type === "literal") {
        continue;
      }
      text += parts[j].value;
    }
    return text.trim();
  }

  function syncOnboardingStepUI(state) {
    setNodeHidden(state.progress, false);

    for (var panelStep = 1; panelStep <= 2; panelStep++) {
      setNodeHidden(state.panels[String(panelStep)], state.step !== panelStep);
    }
    for (var kickerStep = 1; kickerStep <= 2; kickerStep++) {
      setNodeHidden(state.progressKickers[String(kickerStep)], state.step !== kickerStep);
    }
    if (state.progressBar) {
      state.progressBar.setAttribute("data-step", String(state.step));
    }
  }

  function syncOnboardingStartDate(state) {
    var selectedDate = parseDateValue(state.selectedDate);
    if (selectedDate && !onboardingDateAllowed(state, selectedDate)) {
      selectedDate = null;
    }

    state.selectedDate = selectedDate ? formatDateValue(selectedDate) : "";
    if (state.startDateInput) {
      state.startDateInput.value = state.selectedDate;
    }

    var reference = selectedDate || state.maxDate;
    if (!state.visibleMonth && reference) {
      state.visibleMonth = onboardingMonthStart(reference);
    }
    if (state.visibleMonth) {
      state.visibleMonth = clampOnboardingMonth(state, state.visibleMonth);
    }

    syncOnboardingMonthNav(state);
    syncOnboardingShortcuts(state);
    renderOnboardingDayOptions(state);
    syncOnboardingSelectedReadout(state);
  }

  function selectOnboardingDate(state, value) {
    var selected = parseDateValue(value);
    if (!onboardingDateAllowed(state, selected)) {
      return;
    }

    state.selectedDate = formatDateValue(selected);
    state.focusDay = "";
    state.visibleMonth = onboardingMonthStart(selected);
    clearOnboardingStatus(state, "1");
    syncOnboardingStartDate(state);
  }

  function moveOnboardingMonth(state, step) {
    if (!state.visibleMonth) {
      return;
    }

    var target = onboardingMonthOffset(state.visibleMonth, step);
    if (!onboardingMonthAllowed(state, target)) {
      return;
    }

    state.visibleMonth = target;
    syncOnboardingMonthNav(state);
    renderOnboardingDayOptions(state);
  }

  function validateOnboardingStartDate(state) {
    var selected = parseDateValue(state.selectedDate);
    if (!selected) {
      return state.requiredMessage;
    }
    if (!onboardingDateAllowed(state, selected)) {
      return state.outOfRangeMessage;
    }
    return "";
  }

  function syncOnboardingTimezoneFields(state) {
    if (!state || !state.timezoneFields) {
      return;
    }

    var timezone = currentClientTimezone();
    for (var index = 0; index < state.timezoneFields.length; index++) {
      state.timezoneFields[index].value = timezone;
    }
  }

  function syncOnboardingStepTwo(state) {
    var guidance;

    state.cycleLength = clampInteger(state.cycleLength, 28, 15, 90);
    state.periodLength = clampInteger(state.periodLength, 5, 1, 14);
    guidance = cycleGuidanceState(state.cycleLength, state.periodLength);
    state.periodLength = guidance.periodLength;

    if (state.cycleInput) {
      state.cycleInput.value = String(state.cycleLength);
    }
    if (state.periodInput) {
      state.periodInput.value = String(state.periodLength);
    }
    if (state.cycleValue) {
      state.cycleValue.textContent = String(state.cycleLength);
    }
    if (state.periodValue) {
      state.periodValue.textContent = String(state.periodLength);
    }
    syncDayCountValueText(state.cycleInput);
    syncDayCountValueText(state.periodInput);
    syncRangeStepperButtons(document);

    setNodeHidden(state.stepTwoMessages.error, !guidance.invalid);
    setNodeHidden(state.stepTwoMessages.warning, !guidance.warning);
    setNodeHidden(state.stepTwoMessages.adjusted, !guidance.adjusted);
    setNodeHidden(state.stepTwoMessages.periodLong, !guidance.periodLong);
    setNodeHidden(state.stepTwoMessages.cycleShort, !guidance.cycleShort);

    if (state.stepTwoSubmit) {
      state.stepTwoSubmit.disabled = guidance.invalid;
      state.stepTwoSubmit.classList.toggle("btn-disabled", guidance.invalid);
    }

    return guidance;
  }

  // Skipping the mode question answers nothing: every usage_goal radio is
  // cleared so the submit carries no value at all and the server applies the
  // neutral default. The skip control stays a submit button, so a browser
  // without this script still completes onboarding on the same default.
  function clearOnboardingUsageGoalChoice(root) {
    if (!root || !root.querySelectorAll) {
      return;
    }

    var choices = root.querySelectorAll("input[name='usage_goal']");
    for (var index = 0; index < choices.length; index++) {
      choices[index].checked = false;
    }
    bindUsageGoalWarnings(root);
  }

  // The server does not store that step 1 was skipped, so the step-2 form
  // carries it. The field is sent only while the last step-1 answer was the
  // skip; a date given after going back turns it off again.
  function syncOnboardingSkipField(root, skipped) {
    var field = root && root.querySelector ? root.querySelector("[data-onboarding-skip-field]") : null;
    if (field) {
      field.disabled = !skipped;
    }
  }

  // The sticky header wraps to as many rows as the width, locale and text zoom
  // need, so its height is measured on every reveal, never assumed.
  var ONBOARDING_PANEL_GAP_PX = 12;

  function onboardingStickyHeaderBottom() {
    var header = document.querySelector(".paper-header");
    return header ? Math.max(0, header.getBoundingClientRect().bottom) : 0;
  }

  // A step change swaps the panel in place and keeps the scroll the previous
  // step's button left, so the new heading can sit above the viewport, under
  // the header. Its panel is brought up below the header whenever the heading
  // is out of view, and focus moves to the heading so the change is announced.
  // The jump is instant: the content was replaced, there is no motion to show.
  function revealOnboardingStep(state) {
    var panel = state.panels[String(state.step)];
    var heading = panel ? panel.querySelector("[data-onboarding-step-heading]") : null;
    if (!heading) {
      return;
    }
    var headerBottom = onboardingStickyHeaderBottom();
    var headingRect = heading.getBoundingClientRect();
    var viewportHeight = window.innerHeight || document.documentElement.clientHeight;
    if (headingRect.top < headerBottom || headingRect.bottom > viewportHeight) {
      window.scrollTo(0, window.scrollY + panel.getBoundingClientRect().top - headerBottom - ONBOARDING_PANEL_GAP_PX);
    }
    if (typeof heading.focus === "function") {
      heading.focus({ preventScroll: true });
    }
  }

  function goToOnboardingStep(state, nextStep) {
    state.step = normalizeOnboardingStep(nextStep);
    clearAllOnboardingStatuses(state);
    syncOnboardingStepUI(state);
    syncOnboardingURL(state);
    revealOnboardingStep(state);
  }

  function bindOnboardingFlows() {
    var roots = document.querySelectorAll("[data-onboarding-flow]");
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      var state = root.__ovumcyOnboardingState;

      if (!state) {
        var picker = root.querySelector("[data-onboarding-picker]");
        var lang = String(root.getAttribute("data-lang") || "en") || "en";

        state = {
          root: root,
          step: normalizeOnboardingStep(root.getAttribute("data-initial-step")),
          minDate: parseDateValue(root.getAttribute("data-min-date")),
          maxDate: parseDateValue(root.getAttribute("data-max-date")),
          selectedDate: String(root.getAttribute("data-last-period-start") || ""),
          cycleLength: clampInteger(root.getAttribute("data-cycle-length"), 28, 15, 90),
          periodLength: clampInteger(root.getAttribute("data-period-length"), 5, 1, 14),
          periodExceedsCycleMessage: String(root.getAttribute("data-period-exceeds-cycle-message") || "Period length must not exceed cycle length."),
          lang: lang,
          weekStartShift: root.getAttribute("data-week-start") === "monday" ? 1 : 0,
          monthFormatter: new Intl.DateTimeFormat(lang, { month: "long", year: "numeric" }),
          monthNames: parseMonthNames(root.getAttribute("data-month-names")),
          weekdayFormatter: new Intl.DateTimeFormat(lang, { weekday: "short" }),
          dayNameFormatter: new Intl.DateTimeFormat(lang, { day: "numeric", month: "long", year: "numeric" }),
          visibleMonth: null,
          progress: root.querySelector("[data-onboarding-progress]"),
          progressBar: root.querySelector("[data-onboarding-progress-bar]"),
          picker: picker,
          startDateError: root.querySelector("[data-onboarding-start-date-error]"),
          requiredMessage: picker ? String(picker.getAttribute("data-required-message") || "") : "",
          outOfRangeMessage: picker ? String(picker.getAttribute("data-out-of-range-message") || "") : "",
          startDateInput: root.querySelector("[data-onboarding-start-date]"),
          monthTitle: root.querySelector("[data-onboarding-month-title]"),
          previousMonthButton: root.querySelector("[data-onboarding-month-prev]"),
          nextMonthButton: root.querySelector("[data-onboarding-month-next]"),
          weekdaysContainer: root.querySelector("[data-onboarding-weekdays]"),
          dayOptionsContainer: root.querySelector("[data-onboarding-day-options]"),
          selectedReadout: root.querySelector("[data-onboarding-selected-date]"),
          shortcutButtons: root.querySelectorAll("[data-onboarding-shortcut]"),
          cycleInput: root.querySelector("[data-onboarding-cycle-length]"),
          periodInput: root.querySelector("[data-onboarding-period-length]"),
          cycleValue: root.querySelector("[data-onboarding-cycle-length-value]"),
          periodValue: root.querySelector("[data-onboarding-period-length-value]"),
          stepTwoSubmit: root.querySelector("[data-onboarding-step2-submit]"),
          panels: {
            "1": root.querySelector("[data-onboarding-panel='1']"),
            "2": root.querySelector("[data-onboarding-panel='2']")
          },
          progressKickers: {
            "1": root.querySelector("[data-onboarding-progress-kicker='1']"),
            "2": root.querySelector("[data-onboarding-progress-kicker='2']")
          },
          stepTwoMessages: {
            error: root.querySelector("[data-onboarding-step2-message='error']"),
            warning: root.querySelector("[data-onboarding-step2-message='warning']"),
            adjusted: root.querySelector("[data-onboarding-step2-message='adjusted']"),
            periodLong: root.querySelector("[data-onboarding-step2-message='period-long']"),
            cycleShort: root.querySelector("[data-onboarding-step2-message='cycle-short']")
          },
          timezoneFields: root.querySelectorAll("[data-onboarding-timezone-field]"),
          statusTargets: {
            "1": root.querySelector("#onboarding-step1-status"),
            "2": root.querySelector("#onboarding-step2-status")
          }
        };
        root.__ovumcyOnboardingState = state;
        renderOnboardingWeekdays(state);

        root.addEventListener("click", function (event) {
          var currentState = this.__ovumcyOnboardingState;

          var skipUsageGoalButton = closestFromEvent(event, "[data-onboarding-usage-goal-skip]");
          if (skipUsageGoalButton && this.contains(skipUsageGoalButton)) {
            clearOnboardingUsageGoalChoice(this);
            return;
          }

          var stepButton = closestFromEvent(event, "[data-onboarding-go-step]");
          if (stepButton && this.contains(stepButton)) {
            goToOnboardingStep(currentState, stepButton.getAttribute("data-onboarding-go-step"));
            return;
          }

          var monthButton = closestFromEvent(event, "[data-onboarding-month-prev], [data-onboarding-month-next]");
          if (monthButton && this.contains(monthButton)) {
            moveOnboardingMonth(currentState, monthButton.hasAttribute("data-onboarding-month-next") ? 1 : -1);
            return;
          }

          var shortcutButton = closestFromEvent(event, "[data-onboarding-shortcut]");
          if (shortcutButton && this.contains(shortcutButton)) {
            var shortcutDate = onboardingShortcutDate(currentState, shortcutButton.getAttribute("data-onboarding-shortcut"));
            if (shortcutDate) {
              selectOnboardingDate(currentState, formatDateValue(shortcutDate));
            }
            return;
          }

          var dayButton = closestFromEvent(event, "button[data-onboarding-day-option]");
          if (dayButton && this.contains(dayButton)) {
            selectOnboardingDate(currentState, dayButton.getAttribute("data-onboarding-day-value"));
          }
        });

        root.addEventListener("keydown", function (event) {
          var currentState = this.__ovumcyOnboardingState;
          var cell = closestFromEvent(event, "button[data-onboarding-day-option]");
          var step = dayGridArrowStep(event);
          if (cell && step && currentState.dayOptionsContainer && currentState.dayOptionsContainer.contains(cell)) {
            event.preventDefault();
            moveOnboardingDayFocus(currentState, cell, step);
          }
        });

        root.addEventListener("input", function (event) {
          var currentState = this.__ovumcyOnboardingState;
          if (!event.target || !event.target.matches) {
            return;
          }

          if (event.target.matches("[data-onboarding-cycle-length]")) {
            currentState.cycleLength = event.target.value;
            clearOnboardingStatus(currentState, "2");
            syncOnboardingStepTwo(currentState);
            announceGuidanceWhenSettled(this, this.querySelectorAll("[data-onboarding-step2-message]"));
            return;
          }

          if (event.target.matches("[data-onboarding-period-length]")) {
            currentState.periodLength = event.target.value;
            clearOnboardingStatus(currentState, "2");
            syncOnboardingStepTwo(currentState);
            announceGuidanceWhenSettled(this, this.querySelectorAll("[data-onboarding-step2-message]"));
          }
        });

        // htmx sends from its own listener on the form and ignores a cancelled
        // submit, so a missing date is refused while the event is still
        // travelling down to the form: it never reaches htmx.
        root.addEventListener("submit", function (event) {
          var form = event.target;
          var currentState = this.__ovumcyOnboardingState;
          var startDateError;
          if (!form || !form.matches || !form.matches("form[data-onboarding-form-step='1']")) {
            return;
          }
          startDateError = onboardingStepOneRefusal(currentState, event.submitter);
          if (startDateError) {
            event.preventDefault();
            event.stopPropagation();
            clearOnboardingStatus(currentState, "1");
            renderOnboardingStartDateError(currentState, startDateError);
          }
        }, true);

        root.addEventListener("submit", function (event) {
          var form = event.target;
          var currentState = this.__ovumcyOnboardingState;
          var guidance;
          if (form && form.matches && form.matches("form[data-onboarding-form-step='1']")) {
            syncOnboardingTimezoneFields(currentState);
            // The skip answers step 1 without a date, so it bypasses the date
            // check; the step-2 form is told afterwards, once the server took it.
            currentState.skipStart = !!(event.submitter && event.submitter.matches && event.submitter.matches("[data-onboarding-skip-start]"));
            currentState.sentDate = currentState.selectedDate;
            return;
          }

          if (!form || !form.matches || !form.matches("form[data-onboarding-form-step='2']")) {
            return;
          }

          guidance = syncOnboardingStepTwo(currentState);
          syncOnboardingTimezoneFields(currentState);
          if (!guidance.invalid) {
            clearOnboardingStatus(currentState, "2");
            return;
          }

          event.preventDefault();
          if (currentState.statusTargets["2"]) {
            renderErrorStatus(currentState.statusTargets["2"], currentState.periodExceedsCycleMessage);
          }
        });

        // htmx reads a form when it is submitted, and a second submit waits for
        // the first: the stored start it names is taken again as it leaves.
        root.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
          var body = settingsRequestBody(htmxDetail(event));
          var shown = this.querySelector("[data-onboarding-shown-start]");
          if (body && shown && body.has("shown_start")) {
            body.set("shown_start", shown.value);
          }
        });

        root.addEventListener(HTMX_EVENT.requestDone, function (event) {
          var detail = htmxDetail(event);
          var source = detail.elt || event.target;
          var form = source && source.matches && source.matches("form[data-onboarding-form-step]") ? source : null;
          if (!form || !detail.successful) {
            return;
          }

          switch (form.getAttribute("data-onboarding-form-step")) {
            case "1":
              syncOnboardingSkipField(this, this.__ovumcyOnboardingState.skipStart === true);
              if (settingsSaveAccepted(detail)) {
                noteOnboardingStepSent(this, "1");
                noteOnboardingStoredStart(this, settingsRequestBody(detail));
              }
              goToOnboardingStep(this.__ovumcyOnboardingState, 2);
              break;
          }
        });

        root.addEventListener(HTMX_EVENT.beforeResponse, function (event) {
          var detail = htmxDetail(event);
          if (detail.successful && detail.xhr.getResponseHeader("HX-Redirect")) {
            noteOnboardingStepSent(this, "2");
          }
        });
      }

      syncOnboardingStepUI(state);
      syncOnboardingURL(state);
      syncOnboardingTimezoneFields(state);
      syncOnboardingStartDate(state);
      syncOnboardingStepTwo(state);
      if (!root.__ovumcyGuidanceHeard) {
        rememberShownGuidance(root, root.querySelectorAll("[data-onboarding-step2-message]"));
      }
    }
  }

  // ---- Changing the language keeps the answers ------------------------------
  //
  // The language form reloads the page, and an answer not submitted yet exists
  // only in it. A date of a period may not wait in the browser's storage or in
  // an address, so the page in the new language is fetched and put in place of
  // the old one with the answers carried over. Untouched steps take the plain
  // form post.
  function onboardingAnswers(root) {
    var state = root.__ovumcyOnboardingState;
    var goal = root.querySelector("input[name='usage_goal']:checked");
    var skip = root.querySelector("[data-onboarding-skip-field]");
    var ticked = Array.prototype.map.call(root.querySelectorAll("input[type='checkbox']:checked"), function (box) {
      return box.name;
    });
    return {
      date: state.selectedDate,
      cycle: state.cycleInput ? state.cycleInput.value : "",
      period: state.periodInput ? state.periodInput.value : "",
      goal: goal ? goal.value : "",
      skipped: !!(skip && !skip.disabled),
      ticked: ticked
    };
  }

  function fillOnboardingAnswers(root, answers, step) {
    var cycle = root.querySelector("[data-onboarding-cycle-length]");
    var period = root.querySelector("[data-onboarding-period-length]");
    root.setAttribute("data-initial-step", String(step));
    root.setAttribute("data-last-period-start", answers.date);
    root.setAttribute("data-cycle-length", answers.cycle);
    root.setAttribute("data-period-length", answers.period);
    if (cycle && period) {
      cycle.value = answers.cycle;
      period.value = answers.period;
    }
    Array.prototype.forEach.call(root.querySelectorAll("input[name='usage_goal']"), function (choice) {
      choice.checked = choice.value === answers.goal;
    });
    Array.prototype.forEach.call(root.querySelectorAll("input[type='checkbox']"), function (box) {
      box.checked = answers.ticked.indexOf(box.name) !== -1;
    });
    syncOnboardingSkipField(root, answers.skipped);
  }

  function onboardingAccount(scope) {
    var field = scope.querySelector("[data-onboarding-flow] input[name='day_form_account']");
    return field ? field.value : "";
  }

  // The page as long as it holds an answer no step has sent: what the leave
  // question asks about.
  function onboardingWithUnsentAnswers() {
    var root = document.querySelector("[data-onboarding-flow]");
    if (!root || !root.__ovumcySubmittedAnswers) {
      return [];
    }
    return JSON.stringify(onboardingAnswers(root)) === root.__ovumcySubmittedAnswers ? [] : [root];
  }

  // The first step stores the date and the skip; the second finishes, and its
  // redirect leaves nothing behind.
  function noteOnboardingStepSent(root, step) {
    var answers = onboardingAnswers(root);
    var sent;
    if (step === "1") {
      sent = JSON.parse(root.__ovumcySubmittedAnswers);
      sent.date = root.__ovumcyOnboardingState.sentDate;
      sent.skipped = answers.skipped;
      answers = sent;
    }
    root.__ovumcySubmittedAnswers = JSON.stringify(answers);
  }

  // After an accepted first step the account holds what that request posted, so
  // the page answers for that from now on: the date, or none for the skip.
  function noteOnboardingStoredStart(root, body) {
    var shown = root.querySelector("[data-onboarding-shown-start]");
    if (shown && body) {
      shown.value = body.has("skip_last_period") ? "" : String(body.get("last_period_start") || "");
    }
  }

  // The page fetched in another language renders the start stored by now, which
  // the owner of this one has not seen: the value it answers for stays.
  function keepOnboardingShownStart(fresh, root) {
    var from = root.querySelector("[data-onboarding-shown-start]");
    var to = fresh.querySelector("[data-onboarding-shown-start]");
    if (from && to) {
      to.value = from.value;
    }
  }

  function showOnboardingPage(page, root) {
    var fresh = page.querySelector("[data-onboarding-flow]");
    var answers = onboardingAnswers(root);
    var rendered = root.__ovumcyRenderedAnswers;
    var submitted = root.__ovumcySubmittedAnswers;
    var summary;

    if (!fresh || onboardingAccount(page) !== onboardingAccount(document)) {
      throw new Error("not this account's onboarding page");
    }
    [".skip-link", ".paper-header", "[data-pwa-install-offer]", ".app-shell > footer"].forEach(function (selector) {
      var current = document.querySelector(selector);
      var next = page.querySelector(selector);
      if (current && next) {
        current.replaceWith(next);
      }
    });
    Array.prototype.forEach.call(page.body.attributes, function (attribute) {
      document.body.setAttribute(attribute.name, attribute.value);
    });
    document.querySelector('meta[name="csrf-token"]').setAttribute("content", page.querySelector('meta[name="csrf-token"]').getAttribute("content"));
    document.documentElement.lang = page.documentElement.lang;
    document.title = page.title;

    fillOnboardingAnswers(fresh, answers, root.__ovumcyOnboardingState.step);
    keepOnboardingShownStart(fresh, root);
    root.replaceWith(fresh);
    initCSPFriendlyComponents();
    fresh.__ovumcyRenderedAnswers = rendered;
    fresh.__ovumcySubmittedAnswers = submitted;
    window.htmx.process(fresh);

    summary = document.querySelector("[data-language-menu] > summary");
    if (summary) {
      summary.focus({ preventScroll: true });
    }
  }

  function bindOnboardingLanguageSwitch() {
    var switching = false;
    var opened = document.querySelector("[data-onboarding-flow]");
    if (opened && !opened.__ovumcyRenderedAnswers) {
      opened.__ovumcyRenderedAnswers = JSON.stringify(onboardingAnswers(opened));
      opened.__ovumcySubmittedAnswers = opened.__ovumcyRenderedAnswers;
    }
    if (!opened || document.body.dataset.onboardingLanguageBound === "1") {
      return;
    }
    bindSettingsDraftLeaveGuard();
    document.body.dataset.onboardingLanguageBound = "1";

    document.addEventListener("submit", function (event) {
      var form = event.target;
      var root = document.querySelector("[data-onboarding-flow]");
      var body;
      if (!root || !form.matches("[data-language-switch-form]") || !event.submitter) {
        return;
      }
      if (switching) {
        event.preventDefault();
        return;
      }
      var current = JSON.stringify(onboardingAnswers(root));
      if (current === root.__ovumcyRenderedAnswers && current === root.__ovumcySubmittedAnswers) {
        return;
      }
      event.preventDefault();
      switching = true;
      body = new URLSearchParams(new FormData(form));
      body.set(event.submitter.name, event.submitter.value);
      window.fetch(form.getAttribute("action"), {
        method: "POST",
        credentials: "same-origin",
        headers: { Accept: "text/html" },
        body: body
      }).then(function (response) {
        if (!response.ok) {
          throw new Error("language not switched");
        }
        return response.text();
      }).then(function (text) {
        showOnboardingPage(parseHTMLDocument(text), root);
      }).catch(function () {
        window.showToast(document.body.getAttribute("data-request-failed") || "", "error");
      }).finally(function () {
        switching = false;
      });
    });
  }
