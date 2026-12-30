# Security audit history

_Part of the [Ovumcy security policy](../../SECURITY.md)._

Past security audits of Ovumcy Web, newest release first. The current state (what is open, what was
checked and what was not) is on the [Trust Center](https://ovumcy.com/trust-center/web); this file
keeps the rounds that led to it and does not repeat later changes.

Every round below was internal and AI-assisted. None was an independent professional audit, no
external party has verified the results, and the full audit package is not published. A figure
belongs to the commit it was measured on.

## v3.1.0 (2026-12-27)

### Rounds

All of them ran on `main` before the release. What changed between two rounds was read in the later one.

| Date | Scope | Type | Result |
| --- | --- | --- | --- |
| 2026-12-23 | `main` `eb5102ef`, changes since v3.0.1 | Adversarial review, internal and AI-assisted: code reading, with throwaway tests for the main findings | Two availability defects that a signed-in account could cause, both fixed before the release. The other findings, medium and low, did not block it |
| 2026-12-23 | `main` `b322c304` | Release gate, internal and AI-assisted: evidence behind the ASVS rows, tests, changelog, upgrade notes | No new blocking defect in the code. Some ASVS rows had been counted as met without meeting the full text; upgrade notes and tests of the start-up wiring were missing. Both were added |
| 2026-12-23 | `main` `24c6fa5f`, changes since v3.0.1 | Detection and recovery review, internal and AI-assisted | One more availability defect, fixed before the release. Errors and gaps in the rollback notes and the incident runbook were corrected |
| 2026-12-23 | `main` `960b842a`, changes since v3.0.1 | Security read, internal and AI-assisted; reading only. Included cross-account access, stored XSS and ID token checks | Nothing that blocks the release; five low findings left for a later release |
| 2026-12-23 | `main` `45705d6c` and three open pull requests | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release yet, mostly for defects whose fixes were still open. It found no access to another owner's records and no way to lose a note. Among the points confirmed and fixed: a symptom name printed by a failed `ovumcy repair`, and an export logged as a success before it was sent |
| 2026-12-24 | `main` `4ee0e6ab`, everything merged after `45705d6c` | Release gate, internal and AI-assisted: code reading, load at 512 MiB, upgrade and way back | Found nothing that blocks the release, and was wrong: the next check found three defects in the same code. Low findings were left for a later release |
| 2026-12-24 | `main` `4ee0e6ab` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release. In a time zone that skipped a day, an export could leave out or repeat a stored day; a symptom renamed during an export could appear under two names; two tabs that ended devices at the same moment could sign the owner out. All three confirmed and fixed, and none was in a release. While fixing the third we found that "Log out" could report success while a session that had just replaced its own stayed signed in; fixed too |
| 2026-12-24 | `main` `0b42b0cf` | Repeated gate, internal and AI-assisted: the fixes, skipped dates, two tabs, upgrade and way back | Nothing that blocks the release in what it covered. It did not look at cycle starts |
| 2026-12-24 | `main` `0b42b0cf` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for two defects that v3.0.1 has too: a cycle start could disappear without a question, and a restore could drop one without saying so. Both confirmed and fixed |
| 2026-12-24 | `main` `a262dede` | Repeated gate, internal and AI-assisted: both fixes on running servers, upgrade and way back, skipped dates, the ASVS rows the fix touches | Nothing that blocks the release |
| 2026-12-24 | `main` `a262dede`, changes since `0b42b0cf` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release. Both earlier fixes held. The question before replacing a cycle start named one date while the replace cleared every start of the period, and a consent given on an outdated page could clear another start. Both confirmed; v3.0.1 has them too. Fixed, together with a third case found while fixing them: an outdated Settings page put an old start back |
| 2026-12-24 | `main` `63d4f580` | Repeated gate, internal and AI-assisted: the three fixes on running servers, upgrade and way back, skipped dates | Nothing that blocks the release |
| 2026-12-25 | `main` `63d4f580`, changes since `a262dede` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release. Five ways a page opened before the data changed elsewhere could overwrite or delete it: a cycle start, the starts cleared with a period day, a note on a deleted day, the day form without JavaScript, and a symptom's name or icon. All five confirmed; v3.0.1 has them too. Fixed, together with the same fault in the other forms, which we then searched one by one |
| 2026-12-25 | `main` `452f54b2` | Repeated gate, internal and AI-assisted: every outdated form on running servers, two accounts in one browser, upgrade and way back, skipped dates | Nothing that blocks the release |
| 2026-12-25 | `main` `452f54b2`, changes since `63d4f580` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for six cases. The save of a closing page could drop a newer cycle start or measurement detail; clearing a temperature removed a newer exclusion; a reminder label allowed for one webhook address stayed allowed for another; Settings took two start dates around a skipped day for one; an old first setup step replaced a newer start; text typed during an undo was lost. All six confirmed and fixed, together with more of the same kind that we then searched for |
| 2026-12-26 | `main` `5255c5e2` | Repeated gate, internal and AI-assisted: outdated and closing pages on running servers and in a real browser, upgrade and way back, skipped dates, the ASVS rows the fixes touch | One more availability defect: a day saved by an account with about 20,000 days held up everyone's saves on SQLite for seconds. Reduced to about one second before the release |
| 2026-12-26 | `main` `5255c5e2`, changes since `452f54b2` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for five cases. The last save of a closing page could overwrite a note, and, separately, an exclusion or a cycle start stored elsewhere while the page's earlier save was open; a page said "Saved" for a cycle-start answer that was not carried out; a save could be lost together with the one replacing it when that one failed to commit; un-ticking a period day cleared days another tick had filled. All five confirmed and fixed; v3.0.1 has the last one too |
| 2026-12-26 | `main` `c5cf524d` | Repeated gate, internal and AI-assisted: the five fixes on running servers and in a real browser, upgrade and way back, a very long history | Many saves at once of an account with about 20,000 days held up the other accounts on SQLite for up to a minute. Fixed before the release: they now wait for about one save |
| 2026-12-26 | `main` `c5cf524d`, changes since `5255c5e2` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for four cases. An outdated Settings page removed a restored day when the period start was corrected on it; deleting a day destroyed a hidden note without saying so; auto-fill put back a period day un-ticked by hand; an outdated page saved a symptom renamed since. Three confirmed and fixed; the auto-fill case is intended, since taking a tick back starts those days from scratch, and is now documented. A search for the same kinds of fault in every other form found one more, fixed too |
| 2026-12-26 | `main` `56585749`, changes since `c5cf524d` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for two cases. A page opened without a hidden field deleted that field's stored value, a note for example, when its owner settled a refused save on it; and with five or more unanswered saves of one page, the first arriving last overwrote a newer one. Both confirmed and fixed, with the smaller findings and more of the same kind found on the way |
| 2026-12-27 | `main` `eafb1bf8`, changes since `56585749` | Cross-check with an AI model of another vendor, from public sources | Verdict: do not release, for three cases. "Keep mine" on a refused save took back a symptom ticked elsewhere; a late answer to an older save made "Clear today" refuse; without JavaScript, a day typed before the sign-in ended was lost on Save. All three confirmed and fixed; v3.0.1 has the first and the third too |
| 2026-12-27 | `main` `06c336fe`, changes since `eafb1bf8` | Cross-check with an AI model of another vendor, from public sources | One case: a tick on an archived symptom was taken back when another archived one had been renamed. Fixed. No further cross-check ran after that fix; that model's two reproducing tests passed on it |
| 2026-12-27 | `main` `337feff1`, changes since `56585749` | Repeated gate, internal and AI-assisted: outdated and closing pages on running servers and in a real browser, a day saved after the sign-in had ended, upgrade and way back, skipped dates, a security check of the changes by reading, the ASVS rows they touch | Nothing that blocks the release; one low and two informational findings left for a later release |

### Fixed before the release

Three ways a signed-in account could stop the server, or its reminders, for everyone on it. v3.0.1 has all three:

- **Restore memory.** A small compressed file could make the server use most of its memory. A restore now keeps
  memory in proportion to the size of the file.
- **Webhook hang.** An endpoint that answered `101 Switching Protocols` and went silent held up the reminders of
  every other account until a restart. Such an answer now ends the delivery at once.
- **Stored days.** An account could store any number of days, and pages loaded all of them at once. An account now
  holds at most 20,000 days, and whole-history reads leave the note text out and take turns.

Five ways the record of a cycle start could be lost. v3.0.1 has all five:

- **Marking a start.** West of UTC, a start marked on the sixth day after the last period day removed the one before it
  without a question. Now a mark that raises no question leaves every other start alone.
- **Replacing a start.** The question named one date, but the replace cleared every start of the period. Now it names them all.
- **An outdated answer.** A confirmation given on an outdated page cleared starts it had not named. Now nothing is written and the
  question is asked again.
- **An outdated Settings page.** Saving another field put the old start back. Now a start the owner did not edit is left alone, and
  an edit over a newer one is refused.
- **Restore.** When one period of a file held two starts, a restore kept the first and did not report the other. Now it gives
  back both, and a start it leaves out because the account already has one is counted in the answer.

A page left open could work on data it no longer showed. v3.0.1 has all of these. Now the server compares what the page showed
with what is stored, and refuses the write when they differ:

- **Days.** Deleting a day, "Clear", "Undo", un-ticking a period, clearing a temperature and the day form without JavaScript could
  remove something added since.
- **Settings.** An old page could put back a symptom's name or icon, a webhook address, a reminder or a calendar link, and correcting
  the period start on it could remove a day restored since.
- **A renamed symptom.** An old page showed the old name and saved the renamed symptom. Now it is refused, and the page shows the new name.
- **Hidden data.** Deleting a day took along data that Settings hides without a word. Now the question names the kinds.
- **Two accounts in one browser.** A page of the first account could sign the second one out. When both had the same password,
  it could also change that password, clear the data or delete the account.
- **A closing page.** Two saves of one page could arrive in reverse order and leave the older value. A replaced save now writes nothing.
- **"Saved" for nothing.** A page could report a value as saved that the day could no longer hold, or for a field hidden since.
- **Days filled by a tick.** Taking back a mistaken period tick left the days it had filled, or cleared days another tick had filled. Now
  exactly its own days go with it, and the question names them.

**Typed text.** Leaving a day, marking a cycle start or using a button beside a form could drop unsaved text without a word.
Now the text is saved first, kept, or the page asks. Without JavaScript, a day saved after the sign-in had ended comes back as a form that can be saved once the same account has signed in again.

### Runtime evidence

| Check | Ran on | Result |
| --- | --- | --- |
| Memory of the whole process in a container limited to 512 MiB: four accounts at the limit of 20,000 days, with pages, exports, restores and reminders at once | `4ee0e6ab`, SQLite | Peak 323 MiB; the server was not stopped or restarted |
| Largest restores the server accepts, while another account saves | `4ee0e6ab`, SQLite | The longest took 28 seconds, two at once. The other account's saves waited up to 22 seconds; none failed or was lost |
| Upgrade from v3.0.1 with two accounts of 862 days each | `337feff1`, SQLite and PostgreSQL 18 | Sessions and passwords worked; every export was identical to the one before the upgrade |
| Way back: the copy made before the upgrade, restored under v3.0.1 | `337feff1`, SQLite and PostgreSQL 18 | Every export identical. v3.0.1 refused the upgraded database, and after a change to an account signed every owner out, both as documented |
| Export and restore of days under dates a time zone skipped, in four zones, and a rename during a long download | `337feff1`, SQLite and PostgreSQL 18 | Every day once, under its own date; one name per symptom in a file |
| Two starts in one period, made on v3.0.1, upgraded and restored; a new start next to a period in five time zones | `337feff1`, SQLite | Both starts came back; no start was lost without a question |
| The replace question, an answer to an outdated one, and an outdated Settings page | `337feff1`, SQLite and PostgreSQL 18 | Every start named; nothing written on an outdated page |
| Outdated pages: days, cycle starts, symptoms, reminders, webhook, calendar link, and the forms that ask for the password with two accounts in one browser | `337feff1`, SQLite; days and cycle starts on PostgreSQL 18 too | Nothing newer was overwritten or deleted; up-to-date pages saved as usual |
| Two saves of a closing page in reverse order, "Clear today" beside a late save, old Settings and setup pages, in Chromium | `337feff1`, SQLite | The last value stayed; an outdated change was refused with a message |
| Another account's save beside 1 to 60 saves at once of an account with 19,900 days | `c5cf524d`, SQLite | It waited 0.6 to 2.4 seconds. Of the 60, 40 were stored and 20 answered `503` after a minute |
| 2,900 single day saves in a row | `5255c5e2`, SQLite, and v3.0.1 | Median 7 to 9 ms; the longest 47 ms, and 70 ms on v3.0.1 |
| A day with a hidden note, a symptom renamed since on both day forms, and the period start corrected on an old Settings page, in Chromium | `337feff1`, SQLite | Refused with a message, nothing lost, typed text kept; saved once the page showed the current state |
| A day saved without JavaScript after the sign-in had ended: idle for 5 minutes (a limit set for the test), ended on another device, ended by a password change | `337feff1`, SQLite and PostgreSQL 18 | The whole entry came back, escaped and not cacheable; after the idle end and after the sign-out from the other device it was saved once signed in again. The ended cookie opened nothing, another account got no text, and nothing typed was in the log |
| Tests, race detector and security scans in CI | `337feff1` | Green; no open code-scanning, dependency or secret alert |

Not covered: no real identity provider was used; a power cut and network file systems were not tried; the image
was built from the release source, not taken from the registry, so the published image was not the one under test.
For the runs named `337feff1` it was built from that commit; the release adds only texts to it. For the one named
`c5cf524d` it was built from the pull request's last commit, which has the same files, and for the one named `5255c5e2` from
the last pull request before its final commits, which changed no product code.
Memory and waiting times were measured on `4ee0e6ab`, on one computer; other hardware will differ.

### OWASP ASVS 5.0.0 coverage

Counted under the rules stated for v3.0.0 below. It is not a certification: no ASVS level is met.

| Scope | Applicable | PASS | PARTIAL | FAIL | NOT TESTED | BLOCKED |
| --- | --- | --- | --- | --- | --- | --- |
| Level 1 | 59 | 53 | 5 | 0 | 1 | 0 |
| Levels 1–2 | 195 | 174 | 20 | 0 | 1 | 0 |

Counted on `52933487` on 2026-12-26; V15.2.2 was measured again on `c5cf524d`, and the rows that the changes up to
`337feff1` touch were checked again on it. No count moved. Rows that later changes do not touch are carried over, among them
the proxy stacks, TLS to Postgres and key rotation.
Level 3 was not counted again.

Twelve of the 20 PARTIAL rows depend on how the server is run, and the application cannot meet them alone: V3.4.1, V4.1.2,
V12.3.1, V12.3.3, V12.3.4, V13.2.1, V13.2.2, V13.2.4, V13.2.5, V13.3.1, V16.4.2 and V16.4.3 ([operator responsibilities](../self-hosted.md#operator-responsibilities-asvs-50)).
Seven are limits of the application itself: V3.3.3, V3.5.3, V6.2.8, V6.3.3, V14.2.1, V14.3.1 and V16.2.1
([known disclosures](known-disclosures.md), [security invariants](../SECURITY_INVARIANTS.md)). One is a gap in a document:
the inventory of cryptography missed one line (V11.1.2). V12.2.2 needs a publicly trusted
certificate and was not tested.

**Corrected on 2026-12-30.** This section, the changelog and the release text said 175 of 192, with 16 PARTIAL, and 53 of 58 at
level 1. That was wrong. Two requirements counted as met depend on how the server is run (V3.4.1, V4.1.2), the inventory of
cryptography missed one line (V11.1.2), and three requirements left out as not applicable do apply: V5.2.3 and V7.2.3 are met,
V12.3.4 depends on how the server is run. The application did not change. The counts for v3.0.0 below were made with the
earlier list of applicable requirements and were not made again.

The result, evidence and commit of every requirement on `main` are in
[RELEASE_REQUIREMENTS.json](evidence/RELEASE_REQUIREMENTS.json) since 2026-12-30.

### Open findings

Counted again on 2026-12-29: no critical or high one, 10 medium, 111 low and 33 informational. The count takes in every round
since v2.5.0, and accepted and documented findings too. Only weaknesses of the product are counted: a gap in a test or in a
document is not one. The count for `main`, with the fixes made since, is in the same file under `findings`.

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

**Correction of 2026-12-29.** The number of open findings given for these rounds, one medium, was too low. It was not counted
again for v3.0.0; the count for v3.1.0 is [above](#open-findings).

**The original 77 findings**, as the 2026-12-19 re-audit found them: 47 fixed, 5 partially fixed, 10
accepted, 14 still open, 1 not applicable; none regressed. One of the medium ones, health data stored
unencrypted at rest, is a declared design that is now formally accepted. The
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
