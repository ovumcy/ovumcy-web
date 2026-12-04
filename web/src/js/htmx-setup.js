// Built into web/static/js/htmx.min.js right after htmx and its compat
// extension, so it runs in the same task as htmx's constructor: htmx 4 then
// initialises from a setTimeout, and app.js is a separate deferred script that
// may arrive after that timer, or never. Everything htmx must not process the
// page without lives here, never in app.js (WEB-597).
(function () {
  "use strict";

  var htmx = window.htmx;
  if (!htmx || !htmx.config) {
    return;
  }

  // No history handling: htmx 2 copied rendered health data into localStorage
  // and restored it on Back; htmx 4 keeps no snapshot, and no page pushes a
  // URL, so it stays off.
  htmx.config.history = false;
  // htmx 2 had no request timeout; htmx 4 aborts at 60 s. A slow self-hosted
  // server still answers a save, so that answer is waited for.
  htmx.config.defaultTimeout = 0;
  // The compat extension keeps htmx 2's implicit inheritance and leaves
  // 4xx/5xx answers unswapped. Its console line per inherited attribute and its
  // re-fired htmx 2 event names have no listener here.
  htmx.config.compat = { suppressInheritanceLogs: true, doNotTriggerOldEvents: true };

  function requestContext(event) {
    return event && event.detail && event.detail.ctx ? event.detail.ctx : null;
  }

  // htmx 2's allowEval=false. htmx 4 has no such switch; its extension API
  // replaces the constructors it compiles hx-on, js: and trigger-filter code
  // with, so any such code throws here as well as under the CSP.
  // The same hook takes the "ovumcy-htmx" Trusted Types policy (the CSP allows
  // it and "ovumcy", each created once: this one here, the other in app.js):
  // htmx parses every answer through createHTML before it swaps, and copies a
  // <script> in an answer through createScript, which refuses it, so a swap
  // that carries one fails instead of running it. createHTML likewise refuses
  // an answer that declares a shadow root: the app never sends one, and a
  // shadow root would put markup out of reach of htmx's script handling and of
  // the app's document-level guards.
  // The check parses the answer rather than scanning it: htmx parses the same
  // string with Document.parseHTMLUnsafe (or DOMParser), and DOMParser builds
  // the same tree but leaves a declarative shadow root as its <template>, so
  // what is read here is what the browser would attach. The parse needs
  // TrustedHTML under the CSP; it gets it from this same policy, which passes
  // the string through only while the probe runs.
  var probingShadowRoot = false;

  function templateDeclaresShadowRoot(root) {
    var templates = root.querySelectorAll("template");
    for (var i = 0; i < templates.length; i++) {
      // An SVG or MathML <template> has no content and declares nothing.
      if (!templates[i].content) {
        continue;
      }
      var attributes = templates[i].attributes;
      for (var k = 0; k < attributes.length; k++) {
        if (attributes[k].name.indexOf("shadowroot") === 0) {
          return true;
        }
      }
      if (templateDeclaresShadowRoot(templates[i].content)) {
        return true;
      }
    }
    return false;
  }

  function declaresShadowRoot(html, policy) {
    var parsable = String(html);
    // A <template> element only comes from that literal start tag.
    if (parsable.toLowerCase().indexOf("<template") === -1) {
      return false;
    }
    if (policy) {
      probingShadowRoot = true;
      try {
        parsable = policy.createHTML(parsable);
      } finally {
        probingShadowRoot = false;
      }
    }
    return templateDeclaresShadowRoot(new DOMParser().parseFromString(parsable, "text/html"));
  }

  function refuseHtmxEval() {
    if (typeof htmx.registerExtension !== "function") {
      return;
    }
    var refuse = function () {
      throw new Error("htmx JavaScript evaluation is disabled");
    };
    var rules = {
      createHTML: function (html) {
        if (probingShadowRoot) {
          return html;
        }
        if (declaresShadowRoot(html, policy)) {
          throw new Error("htmx declarative shadow roots are disabled");
        }
        return html;
      },
      createScript: function () {
        throw new Error("htmx script execution is disabled");
      }
    };
    var policy = null;
    if (window.trustedTypes && typeof window.trustedTypes.createPolicy === "function") {
      try {
        policy = window.trustedTypes.createPolicy("ovumcy-htmx", rules);
      } catch {
        // Refused by the CSP or already taken: every swap is then refused by
        // the browser, never let through.
        policy = null;
      }
    }
    // Without a policy htmx still gets the rules, so a swapped <script src>
    // stays refused there too.
    htmx.registerExtension("ovumcy-no-eval", {
      init: function (api) {
        api.initSecurity(policy || rules, refuse, refuse);
      }
    });
  }

  // htmx 4 moves a DELETE's fields into the URL query, as it does a GET's. The
  // delete-account and 2FA-disable forms carry the account password, and a URL
  // is kept by history and access logs. The body is lifted out before htmx
  // moves it and put back before the request leaves, so a DELETE goes out with
  // its fields in the body, as under htmx 2. The lift listens on window so it
  // runs after every document listener has added its fields (the CSRF token).
  function keepDeleteBodyOutOfURL() {
    window.addEventListener("htmx:config:request", function (event) {
      var ctx = requestContext(event);
      if (!ctx || !ctx.request || !ctx.request.body || String(ctx.request.method || "").toUpperCase() !== "DELETE") {
        return;
      }
      ctx.ovumcyDeleteBody = ctx.request.body;
      ctx.request.body = new FormData();
    });
    window.addEventListener("htmx:before:request", function (event) {
      var ctx = requestContext(event);
      if (!ctx || !ctx.ovumcyDeleteBody) {
        return;
      }
      ctx.request.body = new URLSearchParams(ctx.ovumcyDeleteBody);
      ctx.ovumcyDeleteBody = null;
    });
  }

  // htmx 4 points ctx.sourceElement at the swap target once a swap removed the
  // element that made the request; htmx 2's detail.elt stayed that element
  // (app.js reads the day editor's autoload marker from it).
  function rememberHtmxRequestSource() {
    document.addEventListener("htmx:config:request", function (event) {
      var ctx = requestContext(event);
      if (ctx && !ctx.ovumcyRequestSource) {
        ctx.ovumcyRequestSource = ctx.sourceElement || null;
      }
    }, true);
  }

  // The lift first: a throw further down must not leave a DELETE unguarded.
  keepDeleteBodyOutOfURL();
  rememberHtmxRequestSource();
  refuseHtmxEval();
})();
