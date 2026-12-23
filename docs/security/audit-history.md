# Security audit history

_Part of the [Ovumcy security policy](../../SECURITY.md)._

Past security audits of Ovumcy Web, newest release first. The current state (what is open, what was
checked and what was not) is on the [Trust Center](https://ovumcy.com/trust-center/web); this file
keeps the rounds that led to it and does not repeat later changes.

Every round below was internal and AI-assisted. None was an independent professional audit, no
external party has verified the results, and the full audit package is not published. A figure
belongs to the commit it was measured on.

## v3.1.0 (in preparation)

Checks made on `main` before the release. They are not the final state: the release commit gets its
own pass, and the OWASP ASVS coverage is counted again on it. Until that count is published here, the
figures under v3.0.0 are the last ones.

| Date | Scope | Type | Result |
| --- | --- | --- | --- |
| 2026-12-23 | `main` `eb5102ef`, changes since v3.0.1 | Adversarial review, internal and AI-assisted: code reading, with throwaway tests for the main findings | Two availability defects that a signed-in account can cause; both must be fixed before the release. The other findings, medium and low, do not block it |
| 2026-12-23 | `main` `b322c304` | Release gate, internal and AI-assisted: evidence behind the ASVS rows, tests, changelog, upgrade notes | No new blocking defect in the code. Some ASVS rows had been counted as met without meeting the full text; upgrade notes and tests of the start-up wiring were missing |
| 2026-12-23 | `main` `24c6fa5f`, changes since v3.0.1 | Detection and recovery review, internal and AI-assisted | One more availability defect that must be fixed before the release. The rollback notes and the incident runbook had errors and gaps |

Not covered: cross-account access to days and exports, stored XSS and ID token checks were not read
again as subjects of their own; no real identity provider was used; no container was run out of
memory; a rollback from 3.1 to 3.0.1 was not run live, and the last restore drill ran on an earlier
commit (`0ff42ad4`).

## v3.0.1 (2026-12-21)

No audit round was run for v3.0.1, and the v3.0.0 checks below were not repeated on it.

v3.0.1 fixes one security defect of v3.0.0 that the rounds below do not list. The IPv6 `/56` and
`/48` attempt limits on password sign-in and the password-reset start never engaged in v3.0.0,
because the client key they are derived from arrives as a `/64` prefix and was read as an address.
The per-`/64` limit and the per-account ceiling worked, so guessing at one account stayed bounded;
failures spread over many accounts from many `/64`s of one allocation did not. From v3.0.1 the
limits apply. IPv4 clients were not affected. The entry is in the [changelog](../../CHANGELOG.md).

## v3.0.0 (2026-12-21)

v3.0.0 is the first release that carries the fixes from the v2.5.0 audit, its two re-audits and the
release gate. Earlier releases, v2.5.0 included, do not.

### Rounds

| Date | Scope | Type | Result |
| --- | --- | --- | --- |
| 2026-12-15 | v2.5.0 (`69b093d4`) | Internal, AI-assisted; isolated stands, synthetic data | 77 findings: 0 critical, 0 high, 5 medium, 34 low, 38 informational |
| 2026-12-16 | `main` `400137dd` | Internal, AI-assisted re-audit, same method | No critical or high finding open; one medium open (health data unencrypted at rest) |
| 2026-12-19 | `main` `72f926b5` | Internal, AI-assisted re-audit of every change since v2.5.0, same method | No new critical, high or medium finding; 2 new low, 7 new informational |
| 2026-12-19 to 12-21 | `main` up to the release commit | Release gate, internal and AI-assisted: adversarial review, detection and recovery review, delta security check, test-suite review, upgrade and restore drills | Every security finding fixed before the tag or accepted; no critical, high or medium finding open besides the accepted one below |

**The original 77 findings**, as the 2026-12-19 re-audit found them: 47 fixed, 5 partially fixed, 10
accepted, 14 still open, 1 not applicable; none regressed. Of the five medium findings, one remains:
health data is stored unencrypted at rest, a declared design that is now formally accepted. The
maintainer accepted nine of the remaining open items, listed under Residual risks on the Trust
Center; fixes for the others were merged before the release and reviewed by the delta security
check, not by a new audit run.

### Fixed after the 2026-12-19 re-audit

Found by it or by the release gate. Each fix below is in v3.0.0:

- An operator-forced password reset of an account that uses two-factor authentication now asks for
  the second factor before it issues anything. Through v2.5.0 it issued a session on the password
  alone.
- A recovery code that answers that challenge is spent at once, so it cannot be presented twice
  while the reset is pending.
- Restoring a backup no longer brings back a linked sign-in identity or a two-factor enrolment that
  was removed after the backup was taken.
- Over plain HTTP, a cross-site request is now also checked by its Origin and Referer headers, on
  top of the CSRF token, and the in-memory CSRF token store is bounded.
- An OpenID Connect ID token whose audience names any party besides this client is refused, unless
  the operator lists that party in `OIDC_ALLOWED_EXTRA_AUDIENCES` (empty by default).
- A release tag no longer moves `latest`; it moves later, through a separate workflow that checks
  the signature and provenance again.
- Detection: every attempt-budget refusal now leaves a log line by default, and every operator
  command that changes state is recorded and reported in the log at the next server start. OIDC
  refusal causes, webhook endpoint changes and recovery-code use are recorded in the audit stream,
  which is off by default (`AUDIT_LOG_ENABLED`, [logging policy](logging.md)).

### Supply-chain items

Six supply-chain hardening items came out of the audit (low or informational severity). All six are
in v3.0.0:

| Item | Status |
| --- | --- |
| A signed SBOM attestation for each platform image | Fixed; first carried by v3.0.0 |
| Release binaries' provenance bound to the release tag | Fixed; first carried by v3.0.0, checked on its binaries |
| A reproducible image manifest for each platform (the multi-platform index is not reproducible) | Fixed; first carried by v3.0.0 |
| Human approval before a release is published | Fixed; v3.0.0 was published after that approval |
| Base-image packages visible to the SBOM and scanners | Fixed; the v3.0.0 SBOM lists them (`ca-certificates`, `tzdata`) for both platforms |
| Release re-runs that leave mirrored tags already at the signed digest untouched | Fixed |

### Runtime evidence

| Check | Ran on | Result |
| --- | --- | --- |
| Security regression suite, 421 cases | `72f926b5` | 341 PASS, 0 FAIL, 78 informational, 2 not tested; the 20 raw failures were deliberate tightenings and their cascades. Docker on Windows only |
| Upgrade from v2.5.0, sessions across the upgrade, restore, downgrade, recovery-code reset, two owners' exports, OIDC audience, webhook delivery, forced reset with two factors | The release candidate, application code identical to v3.0.0; SQLite and PostgreSQL 17 | 9 drills, all passed within the scope each states |
| OpenID Connect sign-in, incl. wrong issuer and foreign audience | `72f926b5` | Both refused live; the issuer comparison on its own is proven at unit level only, and only the `query` response mode was run |
| Tests and race detector in CI | `93634a2d` | Green |

None of the runtime checks above ran on the published image itself; the release-integrity checks did.
No authenticated dynamic scan was run for this release. The release gate's adversarial review read
code only and left stored XSS, CSV formula neutralisation, provider logout and the cookie codec
unread. Not covered by the drills: rebinding a legacy encrypted field on upgrade, the notification
command on a restored database before the first start, and the operator command that links an OIDC
identity by account id.

### OWASP ASVS 5.0.0 coverage

A requirement is PASS only on requirement-specific evidence that was run. This is a coverage count,
not a certification: no ASVS level is met.

| Scope | Applicable | PASS | PARTIAL | FAIL | NOT TESTED | BLOCKED |
| --- | --- | --- | --- | --- | --- | --- |
| Level 1 | 58 | 30 | 26 | 1 | 1 | 0 |
| Levels 1–2 | 192 | 77 | 105 | 8 | 2 | 0 |
| Levels 1–3 | 257 | 92 | 139 | 13 | 13 | 0 |

The full matrix was last built on 2026-12-19 at `72f926b5`, the commit the release gate's re-audit
examined. For v3.0.0, the rows that the release gate's fixes touch were checked again: two-factor
enforcement on an operator-forced password reset, the recovery code, backup restore, CSRF, the
OpenID Connect audience check and the software bill of materials. No row moved: the new evidence
either confirms a PASS or does not close the gap recorded for the row. For example, V6.4.3 (a
password reset must not bypass two-factor authentication) stays PARTIAL although both reset paths
were run on accounts that use two factors, because the recovery-code reset still issues a session
without an authenticator code and not every variant of the forced reset was run. Every other row is
carried over from 2026-12-19 and was not run again on v3.0.0. The runtime checks behind the
re-checked rows ran on the release candidate, whose application code is identical to v3.0.0; only
release workflows and documentation changed after it.
