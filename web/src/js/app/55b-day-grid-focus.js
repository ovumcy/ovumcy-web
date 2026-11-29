  // A month of day buttons is one Tab stop (roving tabindex): the arrow keys
  // move by a day and by a week, skipping disabled days, and stop at the
  // month's edges. Shared by /calendar and the onboarding date picker. The
  // buttons must be every day of the month in order, so seven steps along the
  // list is the same weekday a week later.
  var DAY_GRID_ARROW_STEPS = { ArrowLeft: -1, ArrowRight: 1, ArrowUp: -7, ArrowDown: 7 };

  function dayGridArrowStep(event) {
    if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
      return 0;
    }
    return DAY_GRID_ARROW_STEPS[event.key] || 0;
  }

  function dayGridArrowTarget(buttons, from, step) {
    var index = Array.prototype.indexOf.call(buttons, from);
    if (index < 0) {
      return null;
    }
    for (index += step; index >= 0 && index < buttons.length; index += step) {
      if (!buttons[index].disabled) {
        return buttons[index];
      }
    }
    return null;
  }

  function firstEnabledDayButton(buttons) {
    for (var index = 0; index < buttons.length; index++) {
      if (!buttons[index].disabled) {
        return buttons[index];
      }
    }
    return null;
  }

  function syncDayGridTabStop(buttons, stop) {
    for (var index = 0; index < buttons.length; index++) {
      buttons[index].setAttribute("tabindex", buttons[index] === stop ? "0" : "-1");
    }
  }
