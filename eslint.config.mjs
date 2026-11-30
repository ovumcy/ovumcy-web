import js from "@eslint/js";
import globals from "globals";
import tseslint from "typescript-eslint";

export default [
  {
    ignores: [
      "node_modules/",
      "web/src/js/app/*.js",
      "web/src/js/settings-export/*.js",
      "web/static/js/htmx.min.js",
      "scripts/take-screenshots.mjs"
    ]
  },
  {
    // The app/ and settings-export/ sources are non-standalone IIFE fragments
    // (the wrapper open/close and shared closure are split across files), so
    // they are ignored above and linted through their concatenated bundles
    // instead. settings-export.js is linted on disk; app.js ships minified,
    // so scripts/lint-app-bundle.mjs lints its unminified concatenation under
    // this block's config via the app.js path. build-js.mjs keeps the bundles
    // in sync and the CI stale-bundle guard enforces it.
    files: [
      "web/src/js/**/*.js",
      "web/static/js/chart-lite.js",
      "web/static/js/app.js",
      "web/static/js/settings-export.js"
    ],
    ...js.configs.recommended,
    languageOptions: {
      ecmaVersion: "latest",
      sourceType: "script",
      globals: {
        ...globals.browser,
        htmx: "readonly"
      }
    }
  },
  {
    files: ["scripts/*.mjs"],
    ...js.configs.recommended,
    languageOptions: {
      ecmaVersion: "latest",
      sourceType: "module",
      globals: globals.node
    }
  },
  {
    files: ["web/src/js/__tests__/**/*.mjs"],
    ...js.configs.recommended,
    languageOptions: {
      ecmaVersion: "latest",
      sourceType: "module",
      globals: {
        ...globals.node,
        setImmediate: "readonly"
      }
    }
  },
  // The browser e2e suite. Until this block existed nothing checked e2e/ at
  // all — `lint:js` never scoped there and TypeScript was not a dependency —
  // so a broken signature or a dangling import surfaced only as a failing spec
  // minutes into a browser run. `npm run lint:types` (tsc --noEmit) covers the
  // types; this covers what a type-checker does not judge.
  //
  // Type-AWARE, on purpose. The rule that pays for the whole block is
  // `no-floating-promises`: a Playwright call whose `await` went missing still
  // passes, silently, because the assertion it should have made never runs
  // before the test ends. That is a false GREEN, the failure mode this
  // repository cares about most, and no untyped linter can see it.
  ...tseslint.configs.recommendedTypeChecked.map((config) => ({
    ...config,
    files: ["e2e/**/*.ts", "playwright.config.ts"]
  })),
  {
    files: ["e2e/**/*.ts", "playwright.config.ts"],
    languageOptions: {
      parserOptions: {
        projectService: true,
        tsconfigRootDir: import.meta.dirname
      }
    },
    rules: {
      // The suite's own house style, already followed ~20 times: assert a
      // response is not null, then read it through `!`. Forbidding the
      // assertion would mean rewriting every one of those into a type guard
      // for no gain — the `expect(...).not.toBeNull()` on the line above is
      // what makes the failure legible.
      "@typescript-eslint/no-non-null-assertion": "off",
      // `networkidle` counts every request the browser began, and one aborted
      // by an earlier navigation can stay counted: the wait then runs out the
      // whole test timeout with nothing pending. Wait on the response the
      // action produces, then on htmx having no request in flight
      // (`expectNoHtmxRequestInFlight`, e2e/support/stats-helpers.ts).
      "no-restricted-syntax": [
        "error",
        {
          selector: "Literal[value='networkidle']",
          message:
            "Do not wait on 'networkidle': it can hang on a request an earlier navigation aborted. Wait on the action's own response, then expectNoHtmxRequestInFlight(page)."
        }
      ]
    }
  },
  {
    // Every spec runs on the suite's own `test`, which fails a test on an
    // unallowlisted console error or an uncaught page exception. A spec that
    // imports Playwright's stock `test` instead opts out of that guard
    // silently, and a half-converted suite is worse than an unconverted one:
    // the two halves diverge and nobody can tell which spec is watched. The
    // fixture module re-exports `expect` and the types the specs use, so the
    // conversion is a one-line import swap.
    files: ["e2e/**/*.spec.ts"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          paths: [
            {
              name: "@playwright/test",
              message:
                "Import { expect, test } from './support/fixtures' instead — it fails a test on console errors and page errors."
            }
          ]
        }
      ]
    }
  }
];
