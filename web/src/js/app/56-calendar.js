  // A day opened from the grid opens as the grid opens it, so the edit=1 a
  // dashboard link arrived with is dropped: kept, it would reopen whatever day
  // is current for editing (and bring its panel up) on every reload.
  function calendarDayHref(href, selectedDate) {
    var target = new URL(href, window.location.href);
    if (selectedDate) {
      target.searchParams.set("day", selectedDate);
    } else {
      target.searchParams.delete("day");
    }
    target.searchParams.delete("edit");
    return target.pathname + target.search + target.hash;
  }

  function syncCalendarURL(selectedDate) {
    if (!window.history || typeof window.history.replaceState !== "function") {
      return;
    }

    try {
      window.history.replaceState({}, "", calendarDayHref(window.location.href, selectedDate));
    } catch {
      // Ignore malformed URLs and keep current location unchanged.
    }
  }

  // Prev and Next keep the open day; Today, which names no month, still opens
  // today.
  function syncCalendarMonthNav(selectedDate) {
    var links = document.querySelectorAll("[data-calendar-month-nav] a[href]:not([data-calendar-today])");
    for (var index = 0; index < links.length; index++) {
      try {
        links[index].setAttribute("href", calendarDayHref(links[index].getAttribute("href"), selectedDate));
      } catch {
        // Leave a link with a malformed href as it was rendered.
      }
    }
  }

  function calendarDayButton(root, date) {
    if (!/^\d{4}-\d{2}-\d{2}$/.test(date)) {
      return null;
    }
    var button = root.querySelector('button[data-day="' + date + '"]');
    return button && !button.disabled ? button : null;
  }

  // The month is one Tab stop: the day the arrow keys last reached, else the
  // selected day, else today, else the first open day takes tabindex 0. The
  // arrowed-to day is kept across swaps, which re-run this on every one.
  function calendarTabStop(root, buttons, selectedDate) {
    return calendarDayButton(root, String(root.dataset.calendarFocusDay || "")) ||
      calendarDayButton(root, selectedDate) ||
      root.querySelector('button[data-day][aria-current="date"]:not([disabled])') ||
      firstEnabledDayButton(buttons);
  }

  function syncCalendarSelection(root) {
    var selectedDate = String(root.getAttribute("data-selected-date") || "");
    var buttons = root.querySelectorAll("button[data-day]");
    var tabStop = calendarTabStop(root, buttons, selectedDate);

    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      var selected = button.getAttribute("data-day") === selectedDate;
      button.classList.toggle("selected", selected);
      if (!button.disabled) {
        button.setAttribute("aria-pressed", selected ? "true" : "false");
      }
    }
    syncDayGridTabStop(buttons, tabStop);
  }

  function moveCalendarFocus(root, from, step) {
    var target = dayGridArrowTarget(root.querySelectorAll("button[data-day]"), from, step);
    if (target) {
      root.dataset.calendarFocusDay = target.getAttribute("data-day");
      syncCalendarSelection(root);
      target.focus();
    }
  }

  // The sticky header covers the top of the viewport, so a panel scrolled to
  // the very top would sit under it.
  function calendarHeaderBottom() {
    var header = document.querySelector(".paper-header");
    return header ? Math.max(0, header.getBoundingClientRect().bottom) : 0;
  }

  // Below the month (the stacked phone and tablet layout) the panel is always
  // brought up: there its heading can sit on the last line of the screen, in
  // view and yet behind the tab bar, while everything it opened stays below the
  // fold. Beside the month it moves only when its heading is out of view.
  function revealDayPanel(panel, heading) {
    var grid = document.getElementById("calendar-grid-panel");
    var panelTop = panel.getBoundingClientRect().top;
    var stacked = Boolean(grid) && panelTop >= grid.getBoundingClientRect().bottom;
    var headerBottom = calendarHeaderBottom();
    var headingRect = heading.getBoundingClientRect();
    var viewportHeight = window.innerHeight || document.documentElement.clientHeight;
    var hidden = headingRect.top < headerBottom || headingRect.bottom > viewportHeight;
    if (!stacked && !hidden) {
      return;
    }
    window.scrollTo({
      top: window.scrollY + panelTop - headerBottom - 12,
      behavior: scrollIntoViewOptions("start").behavior || "auto",
    });
  }

  // A day opened from the grid, or re-opened by Edit, Cancel or Delete,
  // replaces the control that had focus. Focus goes to the panel heading so it
  // is announced and never falls to the body. The panel a ?day= URL loads on
  // its own leaves focus where the page put it; one loaded for editing is
  // still brought into view, since the owner came to type into it.
  function focusOpenedDayPanel(event) {
    var detail = htmxDetail(event);
    var target = detail.target || event.target;
    if (!target || target.id !== "day-editor") {
      return;
    }
    var heading = target.querySelector("[data-day-editor-heading]");
    if (!heading) {
      return;
    }
    var source = detail.elt;
    if (source && source.hasAttribute && source.hasAttribute("data-day-editor-autoload")) {
      if (source.getAttribute("data-day-editor-autoload") === "edit") {
        revealDayPanel(target, heading);
      }
      return;
    }
    revealDayPanel(target, heading);
    heading.focus({ preventScroll: true });
  }

  // Opening a day replaces the form of the one being edited. The question comes
  // before the click reaches htmx or the selection below, so staying leaves the
  // grid, the address and the panel as they are.
  function bindCalendarDayLeaveGuard() {
    var agreed = false;
    if (document.body.dataset.calendarDayLeaveGuardBound === "1") {
      return;
    }
    document.body.dataset.calendarDayLeaveGuardBound = "1";

    document.addEventListener("click", function (event) {
      var button = closestFromEvent(event, "[data-calendar-view] button[data-day]");
      var forms = button && !agreed && isPrimaryClick(event) ? dayEditorFormsWithEdits() : [];
      var date;
      if (!forms.length) {
        return;
      }
      event.preventDefault();
      event.stopImmediatePropagation();
      date = String(button.getAttribute("data-day") || "");
      confirmSettingsDraftDiscard(forms[0], function () {
        // A save answered meanwhile has redrawn the grid with new buttons.
        var target = calendarDayButton(document, date);
        if (target) {
          agreed = true;
          target.click();
          agreed = false;
        }
      });
    }, true);
  }

  function dayPanelDraft() {
    return JSON.stringify(Array.prototype.map.call(document.querySelectorAll("[data-day-editor-form]"), dashboardFormEntries));
  }

  // The grid selection and the address are put back on the day whose form the
  // panel still shows.
  function selectDayPanelDay() {
    var root = document.querySelector("[data-calendar-view]");
    var form = document.querySelector("#day-editor [data-day-editor-form]");
    var date = form ? String(form.getAttribute("data-day-editor-date") || "") : "";
    if (!root || !date) {
      return;
    }
    root.setAttribute("data-selected-date", date);
    syncCalendarSelection(root);
    syncCalendarURL(date);
    syncCalendarMonthNav(date);
  }

  // Day buttons, the editor's own controls and its delete all answer into the
  // panel, in any order. Only the newest request's answer is put there, and not
  // over text typed since it was asked for unless the owner agrees; the day is
  // then asked for again.
  function bindDayPanelAnswerGuard() {
    var asked = 0;
    var newest = 0;
    if (document.body.dataset.calendarDayAnswerGuardBound === "1") {
      return;
    }
    document.body.dataset.calendarDayAnswerGuardBound = "1";

    function panelRequest(event) {
      var detail = htmxDetail(event);
      return detail.ctx && detail.target && detail.target.id === "day-editor" ? detail : null;
    }

    document.addEventListener(HTMX_EVENT.configRequest, function (event) {
      var detail = panelRequest(event);
      if (detail) {
        asked += 1;
        detail.ctx.ovumcyDayPanelRequest = asked;
        detail.ctx.ovumcyDayPanelDraft = dayPanelDraft();
      }
    });

    // htmx holds, drops or declines a request after config:request, so only
    // one that goes out counts. It keeps the place it was asked in: a held one
    // sent late does not outrank a day clicked after it.
    document.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
      var detail = panelRequest(event);
      if (detail && !event.defaultPrevented && detail.ctx.ovumcyDayPanelRequest > newest) {
        newest = detail.ctx.ovumcyDayPanelRequest;
      }
    });

    document.addEventListener(HTMX_EVENT.beforeSwap, function (event) {
      var detail = panelRequest(event);
      var forms;
      var request;
      var date;
      var url;
      if (!detail || !detail.ctx.ovumcyDayPanelRequest) {
        return;
      }
      if (detail.ctx.ovumcyDayPanelRequest !== newest) {
        event.preventDefault();
        return;
      }
      forms = dayEditorFormsWithEdits();
      if (!forms.length || detail.ctx.ovumcyDayPanelDraft === dayPanelDraft()) {
        return;
      }
      event.preventDefault();
      request = detail.ctx.request;
      date = detail.elt && detail.elt.getAttribute ? detail.elt.getAttribute("data-day-delete-date") : "";
      url = String(request.method || "").toUpperCase() === "GET" ? request.action : date && "/calendar/day/" + date;
      selectDayPanelDay();
      confirmSettingsDraftDiscard(forms[0], function () {
        var opened = url && /\/calendar\/day\/(\d{4}-\d{2}-\d{2})/.exec(url);
        var button = opened && calendarDayButton(document, opened[1]);
        var root = document.querySelector("[data-calendar-view]");
        if (button && root) {
          root.setAttribute("data-selected-date", opened[1]);
          syncCalendarSelection(root);
          syncCalendarURL(opened[1]);
          syncCalendarMonthNav(opened[1]);
        }
        if (url) {
          window.htmx.ajax("GET", url, { target: "#day-editor", swap: "innerHTML" });
        }
      });
    });

    document.addEventListener(HTMX_EVENT.requestDone, function (event) {
      var detail = panelRequest(event);
      if (detail && detail.finished && !detail.successful && detail.ctx.ovumcyDayPanelRequest === newest) {
        selectDayPanelDay();
      }
    });
  }

  function bindCalendarViews() {
    var roots = document.querySelectorAll("[data-calendar-view]");
    if (roots.length > 0) {
      bindCalendarDayLeaveGuard();
      bindDayPanelAnswerGuard();
    }
    for (var index = 0; index < roots.length; index++) {
      var root = roots[index];
      if (root.dataset.calendarViewBound !== "1") {
        root.dataset.calendarViewBound = "1";

        root.addEventListener("click", function (event) {
          var button = closestFromEvent(event, "button[data-day]");
          if (!button || !this.contains(button)) {
            return;
          }

          var selectedDate = String(button.getAttribute("data-day") || "");
          this.setAttribute("data-selected-date", selectedDate);
          delete this.dataset.calendarFocusDay;
          syncCalendarSelection(this);
          syncCalendarURL(selectedDate);
          syncCalendarMonthNav(selectedDate);
        });

        root.addEventListener("keydown", function (event) {
          if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey || event.shiftKey) {
            return;
          }
          var cell = closestFromEvent(event, "button[data-day]");
          var step = dayGridArrowStep(event);
          if (cell && this.contains(cell) && step) {
            event.preventDefault();
            moveCalendarFocus(this, cell, step);
            return;
          }
          if (event.key === "Escape" && closestFromEvent(event, "#day-editor")) {
            var selected = calendarDayButton(this, String(this.getAttribute("data-selected-date") || ""));
            if (selected) {
              event.preventDefault();
              delete this.dataset.calendarFocusDay;
              syncCalendarSelection(this);
              selected.focus();
            }
          }
        });

        root.addEventListener(HTMX_EVENT.afterSwap, focusOpenedDayPanel);
      }

      syncCalendarSelection(root);
    }
  }

