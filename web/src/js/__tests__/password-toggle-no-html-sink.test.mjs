// The password toggle swaps its eye icon without handing an HTML string to the
// DOM: under a Trusted Types CSP (WEB-575) an innerHTML write is refused, and the
// toggle would stop showing its state. These tests pin the icon swap and that no
// HTML-string sink is touched on the way.

import test from "node:test";
import assert from "node:assert/strict";
import { readAppBundle, loadDOMWithScript } from "./_helpers.mjs";

const APP_BUNDLE = readAppBundle();
const SVG_NS = "http://www.w3.org/2000/svg";

const PAGE = `<!doctype html><html><head></head><body>
  <div>
    <input type="password" id="pw" value="">
    <button type="button" id="toggle" data-password-toggle
      data-show-label="Show password" data-hide-label="Hide password" aria-label="Show password">
      <span data-password-toggle-icon aria-hidden="true"></span>
    </button>
  </div>
</body></html>`;

function spyOnHTMLSinks(window) {
  const writes = [];
  const proto = window.Element.prototype;
  for (const name of ["innerHTML", "outerHTML"]) {
    const descriptor = Object.getOwnPropertyDescriptor(proto, name);
    Object.defineProperty(proto, name, {
      configurable: true,
      get: descriptor.get,
      set(value) {
        writes.push(name);
        descriptor.set.call(this, value);
      }
    });
  }
  const insertAdjacentHTML = proto.insertAdjacentHTML;
  proto.insertAdjacentHTML = function (...args) {
    writes.push("insertAdjacentHTML");
    return insertAdjacentHTML.apply(this, args);
  };
  return writes;
}

test("the password toggle swaps its icon through DOM nodes, never an HTML string", async () => {
  let writes = [];
  const dom = await loadDOMWithScript(APP_BUNDLE, {
    html: PAGE,
    beforeRun(window) {
      writes = spyOnHTMLSinks(window);
    }
  });
  try {
    const document = dom.window.document;
    const button = document.getElementById("toggle");
    const icon = document.querySelector("[data-password-toggle-icon]");

    const shown = icon.querySelector("svg");
    assert.ok(shown, "the bound toggle renders its icon");
    assert.equal(shown.namespaceURI, SVG_NS);
    assert.equal(shown.querySelectorAll("circle").length, 1, "the masked state shows the open eye");

    button.click();
    assert.equal(document.getElementById("pw").type, "text");
    assert.equal(button.getAttribute("aria-label"), "Hide password");
    assert.equal(icon.children.length, 1, "the icon is replaced, not appended to");
    const hidden = icon.querySelector("svg");
    assert.equal(hidden.getAttribute("class"), "password-toggle-svg");
    assert.equal(hidden.querySelectorAll("path").length, 4, "the revealed state shows the struck-out eye");
    assert.equal(hidden.querySelector("path").getAttribute("stroke-linecap"), "round");

    button.click();
    assert.equal(document.getElementById("pw").type, "password");
    assert.equal(icon.querySelector("circle").getAttribute("stroke-linecap"), null);

    assert.deepEqual(writes, [], "no HTML-string sink was written");
  } finally {
    dom.window.close();
  }
});
