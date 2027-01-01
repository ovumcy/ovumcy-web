  // What a day form still owes the server, for both day forms (docs/day-form.md).
  // Three questions, each with its own answer: does the text differ from what the
  // server is known to hold; is a save on the wire; may the text be sent by itself.

  function dayTextDiffers(form) {
    return changedDayFieldNames(dashboardFormEntries(form), dayFormBaseEntries(form)).length > 0;
  }

  function daySaveOpen(form) {
    return !!(form.__ovumcyAutosaveInFlight || form.__ovumcyDaySaveInFlight);
  }

  // After a refusal nothing is sent again until the owner presses or types.
  function daySaveMayGoByItself(form) {
    return dashboardFormIsDirty(form) && !form.__ovumcyAutosaveFailed;
  }

  // Set by the owner's own edit, never by a value the page or browser filled in.
  function dashboardFormIsDirty(form) {
    return form.dataset.autosaveDirty === "true";
  }

  // Whether the page has to stay on its day for this form.
  function dashboardFormHoldsPage(form) {
    return dashboardFormIsDirty(form) || daySaveOpen(form) || !!form.__ovumcyAutosaveFailed;
  }

  // The dashboard saves by itself, so it asks only about text that saving did
  // not take: the last save was refused or never arrived, or the page holds the
  // edit back because the temperature cannot be sent. Leaving still sends it
  // once more, which is why the question does not say it will be dropped.
  function dashboardFormHoldsRefusedEdits(form) {
    return dayTextDiffers(form) &&
      (form.__ovumcySaveRefused === true || !validateTemperatureInputs(form, false));
  }

  // An edit still waiting for its save goes out as the page closes, where nobody
  // sees it refused: a field changed on another device since keeps that value.
  function dashboardFormHoldsUnsavedEdits(form) {
    return dashboardFormHoldsRefusedEdits(form) || (dashboardFormIsDirty(form) && dayTextDiffers(form));
  }

  function daySaveRequestOpen(dayForm) {
    return dayForm.classList.contains("htmx-request");
  }

  // Whether the calendar's day form holds something its Save has not stored.
  // The cycle-start answer is not a day field, but it is typed in all the same.
  function dayEditorFormHoldsEdits(form) {
    return daySaveRequestOpen(form) || dayTextDiffers(form) ||
      !sameDayValues(
        groupDayEntries(dashboardFormEntries(form)).values.cycle_start,
        groupDayEntries(dayFormBaseEntries(form)).values.cycle_start
      );
  }

  // Whether a control that reloads the page has to save this form first. The
  // calendar's cycle-start answer does not count: the mark being pressed is the
  // newer answer to the same question.
  function dayFormHoldsEdits(dayForm) {
    if (!dayForm) {
      return false;
    }
    if (daySaveRequestOpen(dayForm)) {
      return true;
    }
    if (isDashboardSaveForm(dayForm)) {
      return dashboardFormIsDirty(dayForm) || !!dayForm.__ovumcyAutosaveInFlight;
    }
    return dayTextDiffers(dayForm);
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

  function acceptDaySaveSequence(form, sequence) {
    if ((sequence || 0) < (form.__ovumcyDayBaseSequence || 0)) {
      return false;
    }
    form.__ovumcyDayBaseSequence = sequence || 0;
    return true;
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

  // The accepted answer of every save: what it carried is the base, unless a
  // newer save's answer already is (then false, and nothing moves). before is the
  // dashboard's base the save was compared with, null for the calendar's form.
  // header is null when the answer's headers cannot be read.
  function acceptDaySaveAnswer(form, sequence, sent, before, header) {
    if (!acceptDaySaveSequence(form, sequence)) {
      return false;
    }
    setDayFormBase(form, sent, false);
    if (before) {
      noteSaveAcceptedDuringClear(form, before.entries, sent);
    }
    if (header) {
      adoptDaySaveHeaders(form, header);
    }
    return true;
  }
