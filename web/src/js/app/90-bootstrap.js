  // htmx's config and request guards run in htmx.min.js itself, before htmx
  // can process the page: web/src/js/htmx-setup.js.
  initClientTimezone();
  initPWAInstallPrompt();

  onDocumentReady(function () {
    clearSignedOutClientState();
    initThemePreference();
    initAuthPanelTransitions();
    initSignedOutEmail();
    initPasswordToggles();
    initRangeSteppers();
    initLoginValidation();
    initForgotPasswordValidation();
    initRegisterValidation();
    initSettingsPasswordValidation();
    initDeviceSignOutForms();
    initResetPasswordValidation();
    initLoginErrorFocus();
    initConfirmModal();
    initClearDataPasswordConfirmation();
    bindCycleStartConfirmForms();
    bindGoalSwitchKeepsDayEdits();
    bindPeriodOffConfirm();
    initToastAPI();
    initHTMXHooks();
    initCSPFriendlyComponents();
    syncClientTimezone();

    document.addEventListener(HTMX_EVENT.afterSwap, function (event) {
      initCSPFriendlyComponents();
      restoreTypedSectionText(event);
    });
  });
})();
