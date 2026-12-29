# Input Validation & Limits

_Part of the [Ovumcy security policy](../../SECURITY.md)._

What Ovumcy accepts, how values are checked against each other, and which limits apply. The server
enforces every rule here; checks in the browser only save a round trip. Field shapes are in
[`docs/openapi.yaml`](../openapi.yaml), and the restore format is in [`docs/export.md`](../export.md).

## Single Values

| Input | Rule | When it does not fit |
| --- | --- | --- |
| Email | Trimmed and lowercased; a bare address, with no display name or comment | Refused |
| Password | See [Password & Auth Policy](auth-policy-and-rate-limits.md#password--auth-policy) | Refused |
| Recovery code | `OVUM-` plus seven groups of four (or three, for a code issued earlier), letters A–Z and digits | Refused; counts as an attempt when recovering a password, not when the code stands in for the second factor |
| Authenticator code | 6 digits | Refused |
| Display name | Up to 64 characters; no `<`, `>` or control characters | Refused |
| Calendar day | `YYYY-MM-DD`, 1900-01-01 to 9999-12-30 | Refused |
| Mood | 1 to 5, or 0 for none | Refused |
| Temperature | 34.0 to 43.0 °C, or none | Refused |
| Flow, sex activity, mucus, tests, measurement site, cycle factors | One of the listed words | Refused |
| Day notes | Up to 2000 characters | Cut to 2000 |
| Symptom name | Up to 40 characters; no `<`, `>` or control characters | Refused |
| Symptom icon | Up to 16 characters; not `?` alone, no `<`, `>` or control characters | Refused |
| Symptom color | `#RRGGBB` | Refused |
| Cycle length | 15 to 90 days | Refused in Settings; onboarding uses the nearest allowed value |
| Period length | 1 to 14 days | Refused in Settings; onboarding uses the nearest allowed value |
| Age group, usage goal | One of the listed words | Stored as unknown, or as general health |
| Reminder lead time | 0 to 14 days | Refused |
| Cycle-day reminder | Day 1 to 90, hour 0 to 23, label up to 64 characters without control or invisible formatting characters | Refused |
| Webhook address | Absolute `https` URL with a host, port 443 or 8443; the operator can allow `http` and other ports | Refused |

Before a webhook is sent, its destination is checked again; see
[Webhook notifications](../SECURITY_INVARIANTS.md#webhook-notifications-outbound-egress).

A restored file is read more leniently in some places and more strictly in others. The rules are in
[Import (restore)](../export.md#import-restore).

## Values Checked Together

- **Cycle and period length.** The period must be at least 10 days shorter than the cycle.
- **Last period start.** It cannot be in the future. Settings accepts the last 365 days, onboarding the
  last 60.
- **Last period start changed elsewhere.** The Settings form also sends the start it was opened with. An
  untouched start is not saved again. An edited one is refused, with everything else in the form, when the
  stored start has changed since the page was opened. The form sends the stored date too, so a start later
  than the page's today, which the page shows as today, is compared by its real date.
- **Last period start changed during onboarding.** Step 1 and its "later" answer also send the stored start
  the page showed (`shown_start`). Nothing is written when the stored start has changed since, unless it
  already equals what the answer would leave. A request without the field is not checked.
- **Settings changed elsewhere.** The Settings forms also send what each value was rendered with
  (`base_<name>`). Only a value changed on the page is written, so a page opened earlier puts nothing back.
  A value changed both on the page and since it was opened, to two different values, is refused with
  everything else in the form. A form of one value (the display name, the reminder days) is refused also when
  that value was left as shown: saving it asks for it. An interface language left as shown changes neither the
  account nor the cookie. A request without these fields, as an API client sends, is written as sent.
- **Day changed since the page was opened.** A day form also sends a fingerprint of the day as the page
  showed it (`shown_day`). Nothing is written when a delete from that page, or a full save without
  JavaScript, would replace a day that has changed since; when a delete would now take another number of
  neighbouring days with it than its question named, whoever filled them; when un-ticking the period would now do something
  other than what the page showed; or when clearing a temperature would drop details or an exclusion added since. A request
  without the field, as an API client sends, is not checked this way.
- **Delete of a day that holds hidden data.** The question before a delete names the kinds of data on the
  day that Settings hides, never their values, and the delete sends the named kinds back (`delete_hidden`).
  A delete from a page is refused when the day holds a hidden kind it did not name. A request without
  `shown_day` deletes the day as before.
- **Symptom renamed since the page was opened.** A day form sends a symptom by its id, and with it a
  fingerprint of the name it was shown under (`shown_symptom`). A page write that adds or takes off a
  symptom whose name has changed since is refused whole. The refusal names those symptoms by id: they go back
  to what is stored, the page shows the new name of each one it still offers, and everything else chosen or
  typed stays, a symptom only archived since included. A symptom the write leaves alone is not checked.
  Without JavaScript the refusal is a page of its own. It does not say the new name; the day it links back to
  does. The next point says what it gives back.
- **What a refused day save gives back without JavaScript.** What is given back is in that answer's body alone,
  never in an address, a cookie, a log or the database, and the answer is not stored by a cache.
  - *Refused by the save itself* (an invalid value, a day or a symptom changed since, a failed write): the typed
    note, and only the note.
  - *The session has ended* (unused past its limit, ended from another device, or by a password change, a data
    clearing or anything else that ends sessions), and the request still carries its cookie: the whole entry, as a
    form that sends it again once the owner has signed in beside that page. The note is shown and can be edited;
    the other fields are named as sent on too. The cookie has to be one this server issued, within its own
    lifetime, for the account the form was rendered for (`day_form_account`); otherwise nothing is given back.
    The new save is checked like any other, so a day changed since is refused, and so is a save under another
    account, with `409` and none of the text. The page can be saved from for an hour, counted again from the
    sign-in.
  - *Nothing is given back* when the request carries no session cookie, one past its own lifetime, or one of
    another account; when the CSRF check refuses it, as it does for a page left open for more than an hour with no
    other request from the browser; or when a rate limit or a server error answers it. Opening the sign-in page takes the
    cookie of an ended session away, so a save sent after that and before the sign-in is complete leads to the
    sign-in page without the entry. The page of a CSRF refusal says that the entry was not saved and that the
    browser's own Back may still show it.
- **Period start corrected over other days.** Correcting the period start in Settings takes the logged day
  of the old start, and the days filled behind it, along. The form sends a fingerprint of those days
  (`shown_start_days`), and the correction is refused with everything else in the form when they are no longer
  the ones the page showed, for example after a restore. A request without the field is not checked.
- **Day value with nothing to attach to.** A partial day write from a page (one that sends `shown_day` or a
  `base_` field) is refused when it states a flow or a cycle-start answer for a day that is no longer a
  period day, or a temperature detail or exclusion for a day that no longer holds a temperature.
- **Day field hidden since the page was opened.** A page write (`shown_day` or a `base_` field, form body)
  that states a value differing from the stored one for a field the account has since hidden in Settings is
  refused, and the message asks to reload. The settings are read in the write's own transaction. A hidden field
  sent with its stored value, or not sent, is left as stored. When a refused save is settled with "keep mine" or
  "take theirs", the form takes the fields Settings shows by then with their stored values, so a choice never
  clears a field the page was opened without. In a list (symptoms, cycle factors) "keep mine"
  settles each option by itself: one this edit did not change keeps its stored state, whether or not the page
  offered it. Text typed in a field hidden meanwhile stays on the page, and that
  save is refused until the page is reloaded. A page opened while the field was hidden does not know its value: once it is shown again, a delete
  or a full save without JavaScript from that page is refused.
- **Cycle-start answer that no longer applies.** The day form asks whether a new cycle begins on the day. When
  the cycle starts have changed since and the day can no longer be marked by a yes, a page write (`shown_day`
  or a `base_` field) carrying that yes is refused whole, and the page asks the question again. A day that
  already is a cycle start is accepted. A request without those fields is saved without the mark, which the
  answered day shows.
- **Save replaced by a later one.** The page numbers its day writes and sends each one's place (`save_order`):
  its own random id, the form, the number, and the number of the oldest unanswered write it replaces. Once a
  write has committed, an earlier one of the same form, or one its delete replaced, is refused and writes
  nothing, however many went unanswered. An earlier write that landed first does not refuse the later one for
  what it left itself; every other change since the page was opened still does, also in a field the earlier
  save was writing. A delete sent twice by the browser removes nothing the second time. The numbers are held in
  the memory of one server process, per account and bounded, for 5 minutes, each with digests of what its
  write left under a random key of that process. No diary value is kept or logged. After a restart nothing is
  known about earlier saves: a save that depends on one is refused, and a late one is judged by its base values
  alone, which let it through only when the value it would replace is stored again.
- **Symptom changed elsewhere.** A symptom's edit form also sends the name and icon it showed (`base_name`,
  `base_icon`). A field left as shown is not written. An edited one is refused, with everything else in the
  form, when the stored value has changed since. A field sent without its base value is written as sent.
  Hiding a symptom and showing it again also send the name the page showed, and are refused when it has
  another one now.
- **Time zone changed elsewhere.** The background time zone sync sends the stored zone its page was rendered
  with (`base_timezone`). A zone stored since is kept and the sync is refused. A request without the field is
  written as sent.
- **Notification settings changed elsewhere.** The webhook Save and Remove forms send a fingerprint of the
  address and switches they showed (`shown_webhook`), a reminder's edit and remove forms one of the rule
  (`shown_rule`), and a reminder form that sends its label one of the address its warning named
  (`shown_webhook_address`). Nothing is written when what was shown has changed since. A request without a
  field is not checked against it.
- **Calendar link changed since the page was opened.** The two forms that create a calendar link also send
  a fingerprint of the link state the page showed (`shown_feed`). No link is created when another one was
  created, or this one removed, since. A request without the field is not checked this way.
- **Flow and period.** A day that is not a period day has no flow and cannot start a cycle.
- **Period and pregnancy test.** Neither can be newly recorded more than 2 days ahead.
- **Temperature details.** Time, site, "new thermometer" and "leave out of the check" are kept only
  beside a reading.
- **Two cycle starts.** Marking a start that competes with one already recorded needs an explicit
  confirmation. It covers exactly what the question said about the starts, their dates and whether each
  is uncertain: if that has changed since, nothing is written and the question is asked again. An API
  request that sends the dates without the page's `replace_shown` field is judged on the dates alone. A
  future day cannot replace the stored start; a page that still offers it is reloaded.
- **Reminder label.** A cycle-day reminder can send its label only when it has one.
- **Webhook.** Reminders cannot be switched on without a valid address.
- **Export range.** The end cannot come before the start.
- **Symptom name.** It must differ from the account's other symptoms and from the built-in names,
  ignoring case and extra spaces.

## Limits

| Scope | What | Limit |
| --- | --- | --- |
| Request | Body of a restore, compressed and decompressed | 16 MiB |
| Request | Body of any other request | 256 KiB |
| Request | Request line and headers together | 16 KiB by default; `REQUEST_HEADERS_MAX_BYTES` sets it from 4 to 64 KiB |
| Account | Restores in progress larger than 256 KiB, compressed, or of undeclared length | 1 |
| Instance | The same restores, all accounts together | 2 |
| Request | Day records in one restore | 20 000 |
| Account | Entries for one calendar day | 1 |
| Account | Days with an entry | 20 000 |
| Account | Custom symptoms, hidden ones included | 200 |
| Account | Cycle-day reminders | 10 |
| Account | Calendar feed links | 1 |
| Account | Webhook addresses | 1 |
| Account | Webhook test messages | 5 per hour |
| Session | Time without use | 30 minutes, or 7 days with "Remember me", by default; see [Auth sessions](known-disclosures.md#auth-sessions-idle-limits-and-a-long-absolute-lifetime-accepted-design-decision) |
| Account and address | Sign-in, recovery, two-factor and re-authentication attempts | [Rate limits](auth-policy-and-rate-limits.md#rate-limits) |
| Account | Requests reading the whole history at once; further ones wait | 1, and 1 long export |
| Instance | The same, all accounts together | 4, and 16 long exports |
| Instance | Open connections | 1000 by default (`MAX_OPEN_CONNECTIONS`) |
| Instance | Accounts | One by default (`REGISTRATION_MODE=first-owner`); no fixed number when sign-up is open |

## File Upload and Download

Restoring an export is the only upload. The page refuses a file whose name does not end in `.json`, before
it reads or sends it. The request carries the file's text and no name, so the server has none to check: it
accepts only a body declared as `application/json` and checks what is in it.

The file is parsed in memory and never stored, executed or served back. There is no antivirus scan. A file
that is not valid JSON, is too large, or would pass an account limit is refused whole. An unusable day
record is skipped and counted.

Exports are sent as attachments with `nosniff`, so a browser saves them instead of displaying them. In CSV
files, text that a spreadsheet could run as a formula gets a leading `'`.

## Resource-Demanding Operations

| Operation | Why it is costly | What bounds it |
| --- | --- | --- |
| Sign-in, sign-up, recovery, re-authentication | Password hashing is slow by design | Attempt limits per address and per account |
| Restore | Parses a large file and writes many rows in one transaction | 16 MiB, 20 000 records, 20 000 days and 200 custom symptoms in the account; the file is read record by record, so the memory it takes follows its size |
| Pages, statistics and export | Read the account's whole history | 20 000 days; one such read at a time per account and four on the server, without the text of the notes (a save or a restore reads it under the account's lock instead, outside the four); an export with notes is read and sent 100 days at a time |
| Day save | Reads the account's whole history two or three times under a write lock. On SQLite that is the lock of the whole database; on Postgres it is the account's own | 20 000 days, and the shared limits below. One day save per account at a time; on SQLite all writes take turns, first come, first served, so another account waits for the write in progress and not for every save that waits ([measured](../self-hosted.md#concurrency-on-the-sqlite-baseline)) |
| Calendar feed | Can be polled without signing in | Off unless the operator turns it on; then 20 requests per minute per address by default |
| Webhook delivery, OIDC sign-in | Wait for another server | 10 seconds each; a reminder pass sends to up to eight accounts at a time and starts no further request to an account whose address has taken a minute in total |
| An upload that stalls | The server sets memory aside for the declared body as soon as the request's headers are in, before any rate limit | 256 KiB for each request, 1000 open connections; 16 MiB for a restore by a signed-in owner, one at a time per account and two on the server |

Shared limits stand behind these. An address gets 300 requests per minute to `/api/` by default. Every
request has a budget of 60 seconds; past it the answer is `503`, once the work in hand returns. Database
connections are capped at 4 for SQLite and 10 for Postgres, and further queries wait for a free one within
the same 60 seconds.

Open connections are capped at 1000 by default, for the whole server. Past that a new one gets `503` and is
closed; the open ones are served. A request has 30 seconds to arrive in full, and a connection is closed
after 120 seconds without a request, so places come back by themselves. What the cap does not do, and how
to size it: [Open connections](../self-hosted.md#open-connections).

A reverse proxy in front of Ovumcy should wait longer than 60 seconds for a response, or it gives up before
Ovumcy answers.
