  function configureHTMXForCSP() {
    if (!window.htmx || !window.htmx.config) {
      return;
    }

    // No history handling: htmx 2 copied rendered health data into
    // localStorage and restored it on Back; htmx 4 keeps no snapshot, and no
    // page pushes a URL, so it stays off.
    window.htmx.config.history = false;
    // htmx 2 had no request timeout; htmx 4 aborts at 60 s. A slow self-hosted
    // server still answers a save, so that answer is waited for.
    window.htmx.config.defaultTimeout = 0;
    // The compat extension keeps htmx 2's implicit inheritance and leaves
    // 4xx/5xx answers unswapped. Its console line per inherited attribute and
    // its re-fired htmx 2 event names have no listener here.
    window.htmx.config.compat = { suppressInheritanceLogs: true, doNotTriggerOldEvents: true };
    refuseHtmxEval();
    rememberHtmxRequestSource();
    keepDeleteBodyOutOfURL();
  }

  configureHTMXForCSP();
  initClientTimezone();
  initPWAInstallPrompt();

  onDocumentReady(function () {
    clearSignedOutClientState();
    initThemePreference();
    initAuthPanelTransitions();
    initPasswordToggles();
    initLoginValidation();
    initForgotPasswordValidation();
    initRegisterValidation();
    initSettingsPasswordValidation();
    initResetPasswordValidation();
    initLoginErrorFocus();
    initConfirmModal();
    initClearDataPasswordConfirmation();
    bindCycleStartConfirmForms();
    bindPeriodOffConfirm();
    initToastAPI();
    initHTMXHooks();
    initCSPFriendlyComponents();
    syncClientTimezone();

    document.addEventListener(HTMX_EVENT.afterSwap, function () {
      initCSPFriendlyComponents();
    });
  });
})();
