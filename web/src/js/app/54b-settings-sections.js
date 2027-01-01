  // Settings sections collapse on a phone, and only on a phone.
  //
  // Measured at 390px: the page ran 8856 px before the copy pass and 8499 px
  // after it. The length is structural — ten cards open at once — so trimming
  // inside them cannot reach it. Collapsed, the same page is its ten headings.
  //
  // The disclosure is a native <details> rendered OPEN by the server, and this
  // module only closes them, and only while the phone query matches. Three
  // things follow from that shape, and they are the reason for it:
  //   * Without JS, and on every wider screen, the page is what it always was.
  //     Collapsing is an enhancement; it is never a gate in front of a setting.
  //   * The section index above the cards keeps working for free. A link into a
  //     closed card is opened by openDisclosuresAbove, which already walks the
  //     ancestors of a hash target for exactly this — no second mechanism, and
  //     no chance of the index quietly ceasing to navigate.
  //   * A section holding unsaved edits is never closed by this module. Which
  //     forms are dirty is read from dirtySettingsDraftForms rather than
  //     tracked again here.

  var SETTINGS_SECTION_MEDIA = "(max-width: 640px)";

  function settingsSectionDisclosures() {
    var root = document.querySelector("[data-settings-sections]");
    if (!root) {
      return [];
    }
    var found = [];
    // Direct children only: the account card holds a nested section of its own,
    // and folding that one would hide a control inside a control.
    for (var index = 0; index < root.children.length; index++) {
      var node = root.children[index];
      if (node.tagName === "DETAILS" && node.hasAttribute("data-settings-section")) {
        found.push(node);
      }
    }
    return found;
  }

  // Wide screens show ONE section beside the sticky index (owner decision
  // 2026-12-17, mockup desktop-settings-*). The script marks the current card
  // and the index link (aria-current); the stylesheet hides the other cards
  // only on a wide SCREEN and only once [data-settings-single] is set here —
  // so without JS, in print and on a phone every card is still rendered.
  // The current card is the one holding the URL's hash target (deep link,
  // index click, back/forward), else the one already current, else the card a
  // form was just submitted from (its redirect lands on a bare /settings),
  // else the first. A card holding unsaved edits is never hidden.
  var SETTINGS_RETURN_SECTION_KEY = "ovumcy.settings.return-section";

  function settingsSectionHolding(node) {
    var sections = settingsSectionDisclosures();
    for (var index = 0; index < sections.length; index++) {
      if (node && (sections[index] === node || sections[index].contains(node))) {
        return sections[index];
      }
    }
    return null;
  }

  function markSettingsSection(root, id) {
    root.setAttribute("data-settings-current-id", id);
    var sections = settingsSectionDisclosures();
    for (var index = 0; index < sections.length; index++) {
      // The hidden ones carry the marker, not the shown one: a card that
      // replaces itself through htmx arrives unmarked and so stays SHOWN until
      // this re-runs — focus after the swap must not land on a hidden card.
      if (sections[index].id === id) {
        sections[index].setAttribute("data-settings-current", "");
        sections[index].removeAttribute("data-settings-other");
      } else if (settingsSectionHoldsDirtyForm(sections[index])) {
        sections[index].removeAttribute("data-settings-current");
        sections[index].removeAttribute("data-settings-other");
      } else {
        sections[index].removeAttribute("data-settings-current");
        sections[index].setAttribute("data-settings-other", "");
      }
    }
    var links = root.querySelectorAll("[data-settings-section-nav] a[href^='#']");
    for (var linkIndex = 0; linkIndex < links.length; linkIndex++) {
      if (links[linkIndex].getAttribute("href") === "#" + id) {
        links[linkIndex].setAttribute("aria-current", "true");
      } else {
        links[linkIndex].removeAttribute("aria-current");
      }
    }
  }

  // Called by the hash reveal (52-dashboard.js) synchronously on an index
  // click, before the browser's own jump, so the jump finds the card shown.
  function selectSettingsSectionFor(target) {
    var root = document.querySelector("[data-settings-sections]");
    var section = root && target ? settingsSectionHolding(target) : null;
    if (section && section.id) {
      markSettingsSection(root, section.id);
    }
  }

  function settingsReturnSection(remember) {
    try {
      if (remember) {
        window.sessionStorage.setItem(SETTINGS_RETURN_SECTION_KEY, remember);
        return "";
      }
      var stored = window.sessionStorage.getItem(SETTINGS_RETURN_SECTION_KEY) || "";
      window.sessionStorage.removeItem(SETTINGS_RETURN_SECTION_KEY);
      return stored;
    } catch {
      return "";
    }
  }

  // Re-entered after every htmx swap: a card that replaces itself arrives
  // without the marker and is re-marked from the id kept on the stack.
  function bindSettingsSingleSection() {
    var root = document.querySelector("[data-settings-sections]");
    var sections = settingsSectionDisclosures();
    if (!root || !sections.length) {
      return;
    }
    root.setAttribute("data-settings-single", "");
    var id = root.getAttribute("data-settings-current-id");
    // Consumed on every entry: an htmx save's swap clears the id its submit
    // left, so only a full-page redirect carries it to the next load.
    var returnId = settingsReturnSection("");
    if (!id || !document.getElementById(id)) {
      var hashId = String(window.location.hash || "").replace(/^#/, "");
      var fromHash = hashId ? settingsSectionHolding(document.getElementById(hashId)) : null;
      var returned = returnId ? settingsSectionHolding(document.getElementById(returnId)) : null;
      id = fromHash && fromHash.id ? fromHash.id : returned && returned.id ? returned.id : sections[0].id;
    }
    markSettingsSection(root, id);

    if (root.__ovumcySettingsSingleBound) {
      return;
    }
    root.__ovumcySettingsSingleBound = true;
    root.addEventListener("submit", function (event) {
      var section = settingsSectionHolding(event.target);
      if (section && section.id) {
        settingsReturnSection(section.id);
      }
    }, true);
    // Back to the hashless /settings entry leaves the reveal no target, so
    // the first card is current again, as on a fresh load.
    window.addEventListener("hashchange", function () {
      var current = settingsSectionDisclosures();
      if (!window.location.hash && current.length) {
        markSettingsSection(root, current[0].id);
      }
    });
  }

  function settingsSectionHoldsDirtyForm(section) {
    var dirty = typeof dirtySettingsDraftForms === "function" ? dirtySettingsDraftForms() : [];
    for (var index = 0; index < dirty.length; index++) {
      if (section.contains(dirty[index])) {
        return true;
      }
    }
    return false;
  }

  function settingsSectionHoldsHashTarget(section) {
    var id = String(window.location.hash || "").replace(/^#/, "");
    if (!id) {
      return false;
    }
    var target = document.getElementById(id);
    return !!target && (target === section || section.contains(target));
  }

  function applySettingsSectionMode(collapse) {
    var sections = settingsSectionDisclosures();
    for (var index = 0; index < sections.length; index++) {
      var section = sections[index];
      if (!collapse) {
        section.open = true;
        continue;
      }
      if (settingsSectionHoldsDirtyForm(section) || settingsSectionHoldsHashTarget(section)) {
        section.open = true;
        continue;
      }
      section.open = false;
    }
  }

  // The summary is pointer-inert above 640px, but it stays focusable, so Enter
  // on it would still close a section on a screen meant to have none closed.
  // `toggle` does NOT bubble, so this cannot be delegated to the root and is
  // attached per node — idempotently, because the symptoms card replaces
  // itself through htmx and arrives as a different element each time.
  function bindSettingsSectionToggleGuard(section, query) {
    if (section.dataset.settingsSectionBound === "true") {
      return;
    }
    section.dataset.settingsSectionBound = "true";
    section.addEventListener("toggle", function (event) {
      if (!query.matches && !event.target.open) {
        event.target.open = true;
      }
    });
  }

  // An anchor jump into a card scrolls its top edge to the top of the viewport,
  // under the sticky header and, from 640px up, the sticky section index. The
  // cards' scroll-margin-top clears both, but the index wraps to as many rows
  // as the locale and the width need, so its height is measured here and
  // published on the stack as --settings-section-nav-height; the stylesheet's
  // two-row figure is only the default for a page without this script. A page
  // with no index has nothing to clear but the header.
  //
  // The sticky header wraps the same way (text zoom, locale), so its height is
  // measured too and published as --sticky-header-clearance: the header plus
  // the sliver the stylesheet's default carries. Both figures feed the cards'
  // scroll-margin-top and the index's sticky offset, and one observer watches
  // both elements.
  var SETTINGS_STICKY_HEADER_SLIVER_PX = 4;

  function publishSettingsStickyChrome(root, nav, header) {
    if (header && header.offsetHeight > 0) {
      root.style.setProperty(
        "--sticky-header-clearance",
        header.offsetHeight + SETTINGS_STICKY_HEADER_SLIVER_PX + "px"
      );
    }
    // A header that is absent or not laid out (yet) keeps whatever was last
    // published, or the stylesheet default.
    var height = nav ? nav.offsetHeight : 0;
    if (nav && !(height > 0)) {
      // Not laid out (yet): keep whatever was last published, or the default.
      return;
    }
    root.style.setProperty("--settings-section-nav-height", height + "px");
  }

  function bindSettingsSectionNavOffset() {
    var root = document.querySelector("[data-settings-sections]");
    if (!root) {
      return;
    }
    var nav = root.querySelector("[data-settings-section-nav]");
    var header = document.querySelector(".paper-header");
    publishSettingsStickyChrome(root, nav, header);
    // Re-entered after every htmx swap; neither the index nor the header is
    // ever swapped, so one observer per stack node is the whole binding.
    if (root.__ovumcySettingsChromeObserved || (!nav && !header)) {
      return;
    }
    root.__ovumcySettingsChromeObserved = true;
    var republish = function () {
      publishSettingsStickyChrome(root, nav, header);
    };
    if (typeof window.ResizeObserver === "function") {
      var observer = new window.ResizeObserver(republish);
      if (nav) {
        observer.observe(nav);
      }
      if (header) {
        observer.observe(header);
      }
      return;
    }
    window.addEventListener("resize", republish);
  }

  function bindSettingsSectionDisclosures() {
    var sections = settingsSectionDisclosures();
    if (!sections.length || !window.matchMedia) {
      return;
    }

    var query = window.matchMedia(SETTINGS_SECTION_MEDIA);
    for (var index = 0; index < sections.length; index++) {
      bindSettingsSectionToggleGuard(sections[index], query);
    }

    // Re-entered after every htmx swap (initCSPFriendlyComponents is the swap
    // hook), and collapsing is a LOAD-time decision: re-applying it here would
    // shut every section the owner had opened, each time a symptom is added.
    if (document.body.dataset.settingsSectionsBound === "true") {
      return;
    }
    document.body.dataset.settingsSectionsBound = "true";

    applySettingsSectionMode(query.matches);

    var onChange = function (event) {
      applySettingsSectionMode(event.matches);
    };
    if (typeof query.addEventListener === "function") {
      query.addEventListener("change", onChange);
    } else if (typeof query.addListener === "function") {
      query.addListener(onChange);
    }
  }

  // A card that replaces itself (hx-swap="outerHTML" onto its own id) takes the
  // focused control down with it: focus drops to BODY, and a swap that
  // re-sorts the card's rows can leave the row the owner just saved far out of
  // view, with its confirmation. The answer names where the owner should be
  // put back — an element carrying data-focus-after-swap — and this moves
  // focus there and scrolls its row clear of the sticky chrome. The marker is
  // the whole contract, so the egress and account cards can opt in by markup.
  //
  // Only a swap that took the owner's focus is repaired: when focus sat in the
  // swapped region and is gone afterwards, it lands on the marker, else on the
  // card's own summary, so a swap whose target vanished still leaves the
  // owner at the card rather than at the top of the document.
  var FOCUS_AFTER_SWAP_MARKER = "[data-focus-after-swap]";

  function focusAfterSwapRoot(event) {
    var swapped = htmxDetail(event).target;
    return swapped && swapped.isConnected ? swapped : null;
  }

  function scrollIntoViewBelowStickyChrome(node) {
    // The anchor carries the settings-section class, which is where the
    // clearance below the sticky chrome lives; nothing is computed here.
    var anchor = node.closest("[data-focus-scroll-anchor]") || node;
    if (typeof anchor.scrollIntoView === "function") {
      anchor.scrollIntoView({ block: "nearest" });
    }
  }

  // The new message arrives inside the swapped region already holding its
  // text, and a live region that arrives with its content is not announced. So
  // the text of whatever the marker is described by is spoken through ONE
  // page-level polite region that outlives every swap; the region is cleared
  // first and filled on the next tick so an identical message is announced
  // again. This is not the toast stack: a message has one feedback channel.
  function swapAnnouncer() {
    var existing = document.querySelector("[data-swap-announcer]");
    if (existing) {
      return existing;
    }
    var region = document.createElement("div");
    region.className = "sr-only";
    region.setAttribute("role", "status");
    region.setAttribute("aria-live", "polite");
    region.setAttribute("data-swap-announcer", "");
    document.body.appendChild(region);
    return region;
  }

  function announceDescription(marked) {
    var ids = String(marked.getAttribute("aria-describedby") || "").split(/\s+/);
    var parts = [];
    ids.forEach(function (id) {
      var node = id ? document.getElementById(id) : null;
      var text = node ? String(node.textContent || "").replace(/\s+/g, " ").trim() : "";
      if (text) {
        parts.push(text);
      }
    });
    speakThroughPageRegion(parts.join(" "));
  }

  function speakThroughPageRegion(text) {
    if (!text) {
      return;
    }
    var region = swapAnnouncer();
    region.textContent = "";
    window.setTimeout(function () {
      region.textContent = text;
    }, 0);
  }

  function bindFocusAfterSwap() {
    if (document.body.dataset.focusAfterSwapBound === "true") {
      return;
    }
    document.body.dataset.focusAfterSwapBound = "true";

    // Whether focus sat inside a swap target when its swap began, keyed by that
    // target. Overlapping swaps each keep their own entry; an entry is consumed
    // by its afterSwap, and dropped by afterRequest when no swap followed (a
    // beforeSwap with shouldSwap=false has no afterSwap to consume it).
    var focusInsideByTarget = new WeakMap();

    document.addEventListener(HTMX_EVENT.beforeSwap, function (event) {
      var detail = htmxDetail(event);
      var swapped = detail.requestTarget || detail.target;
      if (!swapped || typeof swapped !== "object") {
        return;
      }
      var active = document.activeElement;
      focusInsideByTarget.set(
        swapped,
        Boolean(detail.shouldSwap !== false && active && active !== document.body && swapped.contains(active))
      );
    });

    document.addEventListener(HTMX_EVENT.requestDone, function (event) {
      var requested = htmxDetail(event).requestTarget || htmxDetail(event).target;
      if (requested && typeof requested === "object") {
        focusInsideByTarget.delete(requested);
      }
    });

    document.addEventListener(HTMX_EVENT.afterSwap, function (event) {
      var swapped = htmxDetail(event).requestTarget || htmxDetail(event).target;
      var inside = false;
      if (swapped && typeof swapped === "object") {
        inside = focusInsideByTarget.get(swapped) === true;
        focusInsideByTarget.delete(swapped);
      }
      var root = focusAfterSwapRoot(event);
      if (!root || !root.querySelector) {
        return;
      }
      var marked = root.matches && root.matches(FOCUS_AFTER_SWAP_MARKER) ? root : root.querySelector(FOCUS_AFTER_SWAP_MARKER);
      if (marked) {
        announceDescription(marked);
      }
      var focusLost = focusIsLost();
      // Focus the owner moved elsewhere while the request was in flight is
      // theirs: it moves only when it was in the swapped region or is gone.
      var moveFocus = marked ? inside || focusLost : inside && focusLost;
      if (!moveFocus) {
        return;
      }
      var destination = marked || root.querySelector("summary") || root;
      // preventScroll: the scroll below knows about the sticky chrome, the
      // browser's own focus scroll does not.
      restoreFocus(destination);
      scrollIntoViewBelowStickyChrome(destination);
    });
  }
