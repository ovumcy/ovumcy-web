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
  // The scan follows the HTML tokenizer's attribute rules rather than a regex:
  // an attribute may follow a quoted value with no space, a quote inside an
  // unquoted value is plain text, and a ">" inside a quoted one does not end
  // the tag. It is linear in the answer; an unterminated quote is refused.
  function isTagSpace(ch) {
    return ch === " " || ch === "\t" || ch === "\n" || ch === "\f" || ch === "\r";
  }

  function declaresShadowRoot(html) {
    var text = String(html).toLowerCase();
    var length = text.length;
    var at = text.indexOf("<template");
    while (at !== -1) {
      var j = at + 9;
      var ch = text.charAt(j);
      if (isTagSpace(ch) || ch === "/" || ch === ">") {
        while (j < length) {
          while (j < length && (isTagSpace(text.charAt(j)) || text.charAt(j) === "/")) {
            j++;
          }
          if (j >= length || text.charAt(j) === ">") {
            break;
          }
          var nameStart = j;
          j++;
          while (j < length && !isTagSpace(text.charAt(j)) && "/>=".indexOf(text.charAt(j)) === -1) {
            j++;
          }
          if (text.slice(nameStart, j).indexOf("shadowroot") === 0) {
            return true;
          }
          while (j < length && isTagSpace(text.charAt(j))) {
            j++;
          }
          if (text.charAt(j) !== "=") {
            continue;
          }
          j++;
          while (j < length && isTagSpace(text.charAt(j))) {
            j++;
          }
          var quote = text.charAt(j);
          if (quote === "\"" || quote === "'") {
            var close = text.indexOf(quote, j + 1);
            // A candidate inside a comment or another tag's attribute is not a
            // tag, so its "value" may swallow a real <template>; refuse then.
            if (close === -1 || text.slice(j, close).indexOf("<template") !== -1) {
              return true;
            }
            j = close + 1;
          } else {
            while (j < length && !isTagSpace(text.charAt(j)) && text.charAt(j) !== ">") {
              j++;
            }
          }
        }
      }
      at = text.indexOf("<template", Math.max(j, at + 1));
    }
    return false;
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
        if (declaresShadowRoot(html)) {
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
