  function passwordToggleIconNode(button) {
    if (!button || !button.querySelector) {
      return null;
    }
    return button.querySelector("[data-password-toggle-icon]");
  }

  function buildPasswordToggleSvg(shapes) {
    var ns = "http://www.w3.org/2000/svg";
    var svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("class", "password-toggle-svg");
    svg.setAttribute("focusable", "false");
    svg.setAttribute("aria-hidden", "true");
    for (var index = 0; index < shapes.length; index++) {
      var shape = document.createElementNS(ns, shapes[index][0]);
      var attributes = shapes[index][1];
      for (var name in attributes) {
        shape.setAttribute(name, attributes[name]);
      }
      shape.setAttribute("fill", "none");
      shape.setAttribute("stroke", "currentColor");
      if (shapes[index][2]) {
        shape.setAttribute("stroke-linecap", "round");
        shape.setAttribute("stroke-linejoin", "round");
      }
      shape.setAttribute("stroke-width", "1.8");
      svg.appendChild(shape);
    }
    return svg;
  }

  function updatePasswordToggleLabel(button, isVisible) {
    var showLabel = button.getAttribute("data-show-label") || "Show password";
    var hideLabel = button.getAttribute("data-hide-label") || "Hide password";
    var iconNode = passwordToggleIconNode(button);
    button.setAttribute("aria-label", isVisible ? hideLabel : showLabel);
    if (iconNode) {
      iconNode.replaceChildren(buildPasswordToggleSvg(isVisible ? PASSWORD_HIDE_ICON : PASSWORD_SHOW_ICON));
    }
  }

  function attachPasswordToggles(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var buttons = scope.querySelectorAll("[data-password-toggle]");

    for (var index = 0; index < buttons.length; index++) {
      var button = buttons[index];
      if (button.dataset.passwordToggleBound === "1") {
        continue;
      }

      var field = button.parentElement ? button.parentElement.querySelector("input[type='password'], input[type='text']") : null;
      if (!field) {
        continue;
      }

      button.dataset.passwordToggleBound = "1";
      updatePasswordToggleLabel(button, field.type === "text");

      button.addEventListener("click", (function (input, toggleButton) {
        return function () {
          var reveal = input.type === "password";
          input.type = reveal ? "text" : "password";
          updatePasswordToggleLabel(toggleButton, reveal);
        };
      })(field, button));
    }
  }

  function initPasswordToggles() {
    attachPasswordToggles(document);
    document.body.addEventListener("htmx:afterSwap", function (event) {
      var target = event && event.detail ? event.detail.target : null;
      attachPasswordToggles(target || document);
    });
  }
