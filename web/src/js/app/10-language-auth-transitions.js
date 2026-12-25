  // The language form reloads a signed-out page, and the address typed there
  // exists only in it. It is sent along with the switch, which hands it back to
  // the next page once. It never reaches the browser's storage or a URL.
  function initSignedOutEmail() {
    var field = document.querySelector("[data-signed-out-email]");
    if (!field) {
      return;
    }

    document.addEventListener("submit", function (event) {
      var form = event.target;
      var carried;
      if (!form.matches("[data-language-switch-form]")) {
        return;
      }
      carried = form.querySelector("input[name='email']");
      if (!carried) {
        carried = document.createElement("input");
        carried.type = "hidden";
        carried.name = "email";
        form.appendChild(carried);
      }
      carried.value = field.value;
    });

    // Back must not show the address to whoever pressed it. A page brought back
    // from the back-forward cache still holds it and is loaded anew; on a page
    // fetched again the browser refills what was typed, which is undone.
    window.addEventListener("pageshow", function (event) {
      var entry = window.performance.getEntriesByType("navigation")[0];
      if (event.persisted) {
        Array.prototype.forEach.call(document.querySelectorAll("[data-signed-out-email], [data-language-switch-form] input[name='email']"), function (input) {
          input.value = "";
          input.setAttribute("value", "");
        });
        window.location.reload();
        return;
      }
      if (entry && entry.type === "back_forward") {
        field.value = field.defaultValue;
      }
    });
  }

  function initAuthPanelTransitions() {
    var panel = document.querySelector("[data-auth-panel]");
    if (!panel) {
      return;
    }

    var prefersReducedMotion = window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
    if (!prefersReducedMotion) {
      panel.classList.add("auth-panel-transition");
      panel.classList.add("auth-panel-enter");
      window.requestAnimationFrame(function () {
        panel.classList.remove("auth-panel-enter");
      });
    }

    document.addEventListener("click", function (event) {
      var link = closestFromEvent(event, "a[data-auth-switch]");
      if (!link) {
        return;
      }

      if (event.defaultPrevented || !isPrimaryClick(event)) {
        return;
      }
      if (link.getAttribute("target") === "_blank") {
        return;
      }

      var href = (link.getAttribute("href") || "").trim();
      if (!href || prefersReducedMotion) {
        return;
      }

      event.preventDefault();
      panel.classList.add("auth-panel-transition");
      panel.classList.add("auth-panel-exit");
      window.setTimeout(function () {
        window.location.href = href;
      }, 140);
    });
  }

