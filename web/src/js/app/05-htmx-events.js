  // htmx 4 hands its listeners the request context (`detail.ctx`) where htmx 2
  // handed flat fields; htmxDetail() reads it back in the htmx 2 shape the
  // handlers were written against (WEB-575). An event without a context reads
  // as its own detail.
  //
  // htmx 4 dispatches an event whose element has left the DOM (a form its own
  // swap replaced) on `document`, so request listeners sit on `document`, not
  // on `document.body`.
  var HTMX_EVENT = {
    configRequest: "htmx:config:request",
    beforeRequest: "htmx:before:request",
    beforeResponse: "htmx:before:response",
    responseError: "htmx:response:error",
    beforeSwap: "htmx:before:swap",
    afterSwap: "htmx:after:swap",
    // htmx 2's afterSettle came after every afterSwap listener had run; htmx 4
    // settles before after:swap, so finally:swap is the event that keeps that
    // order (a focus restore must not be overridden by a swap handler).
    afterSettle: "htmx:finally:swap",
    // After the swap and on every outcome, as htmx 2's afterRequest was;
    // htmx 4's own after:request fires before the swap and the error event.
    requestDone: "htmx:finally:request",
    // A request that got no answer: htmx 2's sendError, sendAbort and timeout.
    error: "htmx:error",
    confirm: "htmx:confirm"
  };

  function htmxContextTarget(ctx) {
    var target = ctx ? ctx.target : null;
    if (typeof target === "string") {
      try {
        return document.querySelector(target);
      } catch {
        return null;
      }
    }
    if (!target || target.nodeType !== 1) {
      return null;
    }
    // An outerHTML swap leaves the context holding the replaced node.
    if (!target.isConnected && target.id) {
      return document.getElementById(target.id) || target;
    }
    return target;
  }

  function htmxResponseView(ctx) {
    var response = ctx.response;
    if (!response) {
      return null;
    }
    return {
      status: response.status,
      responseText: typeof ctx.text === "string" ? ctx.text : "",
      getResponseHeader: function (name) {
        return response.headers && typeof response.headers.get === "function" ? response.headers.get(name) : null;
      }
    };
  }

  function htmxDetail(event) {
    var detail = event && event.detail ? event.detail : null;
    var ctx = detail && detail.ctx ? detail.ctx : null;
    if (!ctx) {
      return detail || {};
    }
    var xhr = htmxResponseView(ctx);
    var status = String(ctx.status || "");
    // A plain abort (the page unloading, hx-sync replacing it) is not an
    // outcome: htmx 2 fired no afterRequest for it. A timeout aborts with the
    // reason "timeout" and counts as a failure.
    var aborted = status.indexOf("error: AbortError") === 0;
    var failed = !aborted && status.indexOf("error") === 0;
    var swap = String(ctx.swap || "").trim();
    return {
      ctx: ctx,
      elt: ctx.ovumcyRequestSource || ctx.sourceElement || null,
      target: htmxContextTarget(ctx),
      // The node htmx resolved when the request began, the same object from
      // before:swap to after:swap even when an outerHTML swap replaced it.
      requestTarget: ctx.target && ctx.target.nodeType === 1 ? ctx.target : null,
      xhr: xhr,
      successful: !failed && !!xhr && xhr.status >= 200 && xhr.status < 400,
      // An answer htmx will not put on the page (4xx/5xx under the compat
      // extension, 204, hx-swap="none").
      shouldSwap: swap !== "none" && swap.indexOf("none ") !== 0,
      // False for a request that ended before it was sent (a declined
      // confirm, a cancelled before:request) or was aborted: htmx 2 fired no
      // afterRequest for either.
      finished: failed || !!xhr,
      question: ctx.confirm || null,
      issueRequest: detail.issueRequest,
      // A confirm that ends in neither call holds the element's request queue
      // for good under htmx 4: the next submit of that form never goes out.
      dropRequest: detail.dropRequest
    };
  }

  // htmx 2's allowEval=false. htmx 4 has no such switch; its extension API
  // replaces the constructors it compiles hx-on, js: and trigger-filter code
  // with, so any such code throws here as well as under the CSP.
  // The same hook takes the "ovumcy-htmx" Trusted Types policy: htmx parses
  // every answer through createHTML before it swaps, and copies a <script> in
  // an answer through createScript, which refuses it, so a swap that carries
  // one fails instead of running it.
  function refuseHtmxEval() {
    if (typeof window.htmx.registerExtension !== "function") {
      return;
    }
    var refuse = function () {
      throw new Error("htmx JavaScript evaluation is disabled");
    };
    var rules = {
      createHTML: function (html) {
        return html;
      },
      createScript: function () {
        throw new Error("htmx script execution is disabled");
      }
    };
    // Without a policy (no Trusted Types, or the CSP refused the name) htmx
    // still gets the rules, so a swapped <script src> stays refused there too.
    var policy = createTrustedTypesPolicy("ovumcy-htmx", rules) || rules;
    window.htmx.registerExtension("ovumcy-no-eval", {
      init: function (api) {
        api.initSecurity(policy, refuse, refuse);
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
    window.addEventListener(HTMX_EVENT.configRequest, function (event) {
      var ctx = htmxDetail(event).ctx;
      if (!ctx || !ctx.request || !ctx.request.body || String(ctx.request.method || "").toUpperCase() !== "DELETE") {
        return;
      }
      ctx.ovumcyDeleteBody = ctx.request.body;
      ctx.request.body = new FormData();
    });
    window.addEventListener(HTMX_EVENT.beforeRequest, function (event) {
      var ctx = htmxDetail(event).ctx;
      if (!ctx || !ctx.ovumcyDeleteBody) {
        return;
      }
      ctx.request.body = new URLSearchParams(ctx.ovumcyDeleteBody);
      ctx.ovumcyDeleteBody = null;
    });
  }

  // htmx 4 points ctx.sourceElement at the swap target once a swap removed
  // the element that made the request; htmx 2's detail.elt stayed that
  // element (the day editor's autoload marker is read from it).
  function rememberHtmxRequestSource() {
    document.addEventListener(HTMX_EVENT.configRequest, function (event) {
      var ctx = event && event.detail ? event.detail.ctx : null;
      if (ctx && !ctx.ovumcyRequestSource) {
        ctx.ovumcyRequestSource = ctx.sourceElement || null;
      }
    }, true);
  }

  function htmxRequestElement(event) {
    var source = htmxDetail(event).elt;
    return source && source.nodeType === 1 ? source : getEventTarget(event);
  }
