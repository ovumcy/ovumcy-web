# Data Export Format

Ovumcy supports four export endpoints under `Settings → Export`:

- `GET /api/v1/exports/json` — full per-day records as JSON.
- `GET /api/v1/exports/csv` — full per-day records as CSV.
- `GET /api/v1/exports/summary` — small JSON summary used by the Settings UI.
- `GET /api/v1/exports/cycles` — completed-cycle summaries as CSV.

All four accept an optional date range via query parameters `from` and `to` (`YYYY-MM-DD`, the calendar dates the days were saved under). Omitting them exports everything.

Each export endpoint requires the `owner` role and a valid auth session. CSRF is not required — these are GET reads and the auth cookie alone is sufficient. The examples use the cookie's name with `COOKIE_SECURE=false`; with `COOKIE_SECURE=true` it is `__Host-ovumcy_auth`.

## JSON Export

```http
GET /api/v1/exports/json?from=2026-01-01&to=2026-05-31
Cookie: ovumcy_auth=...
```

Response headers: `Content-Disposition: attachment; filename=ovumcy-export-<YYYY-MM-DD>.json`, `Content-Type: application/json; charset=utf-8`. The filename is unquoted, as the server emits it.

Response body:

```json
{
  "exported_at": "2026-05-17T14:32:01+03:00",
  "entries": [
    {
      "date": "2026-05-17",
      "period": true,
      "cycle_start": false,
      "is_uncertain": false,
      "flow": "medium",
      "mood_rating": 3,
      "sex_activity": "protected",
      "bbt": 36.7,
      "bbt_excluded": false,
      "bbt_time": "06:45",
      "bbt_site": "oral",
      "new_thermometer": false,
      "cervical_mucus": "creamy",
      "mucus_sensation": "moist",
      "mucus_appearance": "creamy",
      "pregnancy_test": "negative",
      "lh_test": "none",
      "cycle_factors": ["stress", "travel"],
      "symptoms": {
        "cramps": true,
        "headache": false,
        "acne": false,
        "mood": false,
        "bloating": true,
        "fatigue": true,
        "breast_tenderness": false,
        "back_pain": false,
        "nausea": false,
        "spotting": false,
        "irritability": false,
        "insomnia": false,
        "food_cravings": false,
        "diarrhea": false,
        "constipation": false,
        "swelling": false
      },
      "other_symptoms": ["my-custom-symptom"],
      "notes": "felt tired all afternoon"
    }
  ],
  "custom_symptoms": [
    { "name": "my-custom-symptom", "icon": "🌙", "color": "#E8799F", "hidden": false }
  ]
}
```

Field semantics:

| Field | Type | Notes |
| --- | --- | --- |
| `exported_at` | RFC 3339 string | Server time at export, in the user's timezone. |
| `entries` | array | One entry per stored day. |
| `last_period_start` | `YYYY-MM-DD` string, optional | The owner's stored start. An account that finished setup on this release or later also carries that day as a period entry in `entries` with the cycle-start mark; an account set up earlier may have a start no logged day carries. Present only when the account has one and the requested range includes it. Restore sets it only on an account that holds none, and not when the account already has that day without a period. |
| `custom_symptoms` | array, optional | Top level, beside `entries`. Every custom symptom of the account, hidden and never logged ones included, **whatever date range was requested**: `name`, `icon`, `color` (`#RRGGBB`) and `hidden` (boolean). Absent when the account has none, and from an export written before it existed. See [Import](#import-restore) for what a restore does with it. |
| `date` | `YYYY-MM-DD` string | The calendar date the day was saved under. A later change of timezone does not move it. |
| `period` | boolean | Whether the day is marked as a period day. |
| `flow` | string | One of `none`, `spotting`, `light`, `medium`, `heavy`. |
| `mood_rating` | integer | User-selected mood scale. Zero means unset. |
| `sex_activity` | string | One of `none`, `protected`, `unprotected`. |
| `bbt` | float | Basal body temperature in Celsius, always — storage is canonical Celsius regardless of the account's display unit, and export emits the stored value unconverted. Emitted only when measured; the key is absent on unmeasured days. On import, an absent key, an explicit `null`, or a legacy `0` are all read as "not measured"; a value outside the accepted range is read as "not measured" too, rather than rejecting the day. A value of the wrong JSON type, such as a number written as a string, refuses the whole file. |
| `bbt_excluded` | boolean | `true` when the owner left that day's reading out of the temperature-shift check; the reading itself is still in `bbt`. Always `false` on a day without a reading. Absent from an export written before it existed; import reads an absent value as `false`, and drops a `true` beside no reading. |
| `bbt_time` | string | Local wall-clock time the reading was taken, `HH:MM` (`00:00`–`23:59`); `""` when none was recorded and always `""` on a day without a reading. Absent from an export written before migration 050; import reads an absent key, a malformed time, or a time beside no reading as "not recorded". |
| `bbt_site` | string | Where the reading was taken: `oral`, `vaginal`, `rectal` or `axillary`; `""` when none was recorded and always `""` on a day without a reading. Absent from an export written before migration 050; import reads an absent key, or a site beside no reading, as "not recorded". |
| `new_thermometer` | boolean | `true` when the owner marked the reading as the first on a new thermometer. Always `false` on a day without a reading. Absent from an export written before migration 050; import reads an absent value as `false`, and drops a `true` beside no reading. |
| `cervical_mucus` | string | One of `none`, `dry`, `moist`, `creamy`, `eggwhite`. Since migration 051 it is derived from the two fields below: the most fertile quality the day recorded, so `eggwhite` for peak-type mucus (a `wet` sensation or a `stretchy` appearance), then `creamy`, `moist`, `dry`, `none`. Kept for files and converters that read the one field. On import it is read only when the record carries neither `mucus_sensation` nor `mucus_appearance`, and is then mapped: `dry` and `moist` to the sensation, `creamy` to a `creamy` appearance, `eggwhite` to a `stretchy` appearance, `none` to `none` for both. |
| `mucus_sensation` | string | What was felt: `none` (nothing felt), `dry`, `moist`, `wet` (wet or slippery). Absent from an export written before migration 051; import then maps `cervical_mucus` as above. |
| `mucus_appearance` | string | What was seen: `none` (nothing seen), `creamy` (thick, creamy or sticky), `stretchy` (clear or stretchy). Absent from an export written before migration 051; import as for `mucus_sensation`. |
| `pregnancy_test` | string | One of `none`, `negative`, `positive`. |
| `lh_test` | string | One of `none`, `negative`, `positive`. A stored result only: it is never read by the cycle or ovulation estimates. Absent from an export written before it existed; import reads an absent value as `none`. |
| `cycle_factors` | array of strings | Factor keys recorded that day, from the closed catalog `stress`, `illness`, `travel`, `sleep_disruption`, `medication_change`, `alcohol`. Any other key rejects the day record on import. |
| `symptoms` | object of booleans | Flags for the 16 built-in symptoms. Always present, even when all false. |
| `other_symptoms` | array of strings | Names of owner-managed custom symptoms recorded that day. |
| `notes` | string | Free-text note. |
| `cycle_start` | boolean | Whether the day is the manually marked start of a cycle. Owner-only. |
| `is_uncertain` | boolean | Whether the owner flagged this day's data as uncertain. Owner-only. |
| `cycle_number` | integer, optional | The day's cycle, counted from 1 at the first cycle start inside the exported range (the start the stats page counts, by the same rule). A cycle opened before the range is not counted, so its days carry neither key: the range limits what leaves the instance. Ignored on import. |
| `cycle_day` | integer, optional | The day's place in its cycle, from 1. Present exactly when `cycle_number` is. Ignored on import. |
| `cycles` | array, optional | Top level, beside `entries`. Present only when the request carries `cycles=1` (Settings → Export → "Include detected cycle summaries"); see [Cycle summaries](#cycle-summaries). Ignored on import. |

The `symptoms` object always contains the same 16 keys, in this order: `cramps`, `headache`, `acne`, `mood`, `bloating`, `fatigue`, `breast_tenderness`, `back_pain`, `nausea`, `spotting`, `irritability`, `insomnia`, `food_cravings`, `diarrhea`, `constipation`, `swelling`. Any other symptom configured by the owner appears in `other_symptoms` as a free-text name.

## CSV Export

```http
GET /api/v1/exports/csv?from=2026-01-01&to=2026-05-31
Cookie: ovumcy_auth=...
```

Response headers: `Content-Disposition: attachment; filename=ovumcy-export-<YYYY-MM-DD>.csv`, `Content-Type: text/csv; charset=utf-8`. The filename is unquoted, as the server emits it.

Columns (in order, single header row):

```
Date, Period, Flow, Mood rating, Sex activity, BBT (C), Cervical mucus,
Cramps, Headache, Acne, Mood, Bloating, Fatigue, Breast tenderness,
Back pain, Nausea, Spotting, Irritability, Insomnia, Food cravings,
Diarrhea, Constipation, Swelling, Cycle factors, Other, Notes, Pregnancy test,
Cycle start, Uncertain, LH test, BBT excluded, BBT time, BBT site,
New thermometer, Mucus sensation, Mucus appearance, Cycle number, Cycle day
```

- `Cycle number` and `Cycle day` are appended after `Mucus appearance`, the same values as the JSON `cycle_number` and `cycle_day`; both cells are empty on a day before the first cycle start inside the range.

- `BBT excluded` is appended after `LH test`: `Yes` when the owner left that day's reading out of the temperature-shift check, `No` otherwise.
- `BBT time`, `BBT site` and `New thermometer` are appended after `BBT excluded`. `BBT time` is `HH:MM` and `BBT site` the same lowercase value as the JSON `bbt_site`; both cells are empty when nothing was recorded. `New thermometer` is `Yes`/`No`. On a day without a reading they are empty, empty and `No`.
- `Mucus sensation` (`None`, `Dry`, `Moist`, `Wet`) and `Mucus appearance` (`None`, `Creamy`, `Stretchy`) are appended after `New thermometer`. `Cervical mucus` keeps its position and labels, derived from the pair as the JSON `cervical_mucus` is.

Cell semantics:

- `Date` is `YYYY-MM-DD`, the calendar date the day was saved under.
- `Period`, and the 16 symptom columns, are `Yes`/`No`.
- `Swelling` was appended after `Constipation` (the last symptom column at the time) rather than at the very end of the file; every column at or after `Cycle factors` therefore shifted one position to the right for files generated after this change. Downstream consumers reading columns by position (not by header name) must account for the shift.
- `Flow`, `Sex activity`, `Cervical mucus`, `Pregnancy test` are human-readable, capitalized labels (e.g. `Spotting`, `Protected`, `Egg white`, `Negative`), not the same lowercase enum strings used by the JSON export.
- `BBT (C)` is always the stored value in Celsius; storage is canonical Celsius regardless of the account's display unit, and export rounds it to two decimals. The cell is empty on days with no measurement. The header keeps the literal text `BBT (C)` for stability even though it always holds Celsius.
- `Cycle factors` is a `; `-separated list of the same human-readable labels the app shows (`Stress`, `Illness`, `Travel`, `Sleep disruption`, `Medication change`, `Alcohol`) — not the lowercase keys the JSON export emits; empty when none were recorded.
- `Other` is a `; `-separated list of owner-managed custom symptom names; empty when none.
- `Notes` is the free-text note; the CSV writer quotes the cell as needed.
- CSV-injection mitigation: `Cycle factors`, `Other`, and `Notes` are the only cells built from user-entered text. In such a cell every `;`-separated piece whose first visible character is `=`, `+`, `-`, `@` (or a full-width form of one), or a tab/CR/LF, gets a leading `'` so spreadsheet apps do not interpret it as a formula.
- `Pregnancy test` was introduced after the 1.1.1 layout and appended after the original columns so existing column positions stay stable, per the stability rule below.
- `Cycle start` and `Uncertain` are `Yes`/`No`. They are appended after `Pregnancy test` so existing column positions stay stable, per the stability rule below. `Cycle start` marks the manually flagged start of a cycle; `Uncertain` marks a day the owner flagged as uncertain. Both are owner-only.
- `LH test` is appended after `Uncertain` so existing column positions stay stable. It is `Negative` or `Positive`, and the cell is empty when no result was recorded.
- The owner's onboarding start (the JSON export's `last_period_start`, under the same range rule) is marked `Cycle start = Yes` on its row. Setup now logs that day as a period day (`Period = Yes`, `Cycle start = Yes`), with auto period fill on or off, so the calendar and both exports agree on it. An account set up before that change, whose start has no logged day, is not backfilled: its file carries a bare row holding only the date and the mark (`Period = No`). Correcting the start in Settings moves that mark to the new date with its period day (a bare old-start row is deleted, one holding other data keeps it without the mark), and replacing the start by marking another day moves the stored start to that day, so the export never carries two starts for one period.

## Cycle summaries

An opt-in description of each completed cycle: the JSON export's `cycles` section with `cycles=1`, and the same rows as their own CSV file from `GET /api/v1/exports/cycles` (`filename=ovumcy-cycles-<date>.csv`, same range parameters, owner only). A cycle is listed when it opened inside the range, its last day is inside it too, and its next start is not after today; oldest first. Every value describes recorded days, as the stats page's cycle history table does; nothing is projected, and nothing is summarised across cycles. The table's luteal length is left out: it is counted from an estimated ovulation. No egress other than these owner downloads carries them.

| JSON field | CSV column | Notes |
| --- | --- | --- |
| `cycle` | `Cycle` | The cycle's `cycle_number`. |
| `start` | `Start` | `YYYY-MM-DD`. |
| `length` | `Length` | Days up to the next start. |
| `shift` | `Temperature shift` | `confirmed` / `no_shift` / `not_assessable` (CSV: `Confirmed`, `None detected`, `Not assessable`) — what the temperature-shift check found in the cycle's readings; `not_assessable` when too few readings were recorded to tell. |
| `shift_rule` | `Shift rule` | The rule that confirmed the shift: `standard`, `fourth_reading`, `one_dip` (CSV: `Standard`, `Fourth reading`, `One dip`); `""` without one. |
| `first_high_cycle_day` | `First higher reading (cycle day)` | Cycle day of the shift's first higher reading; `0` (CSV: empty) without a shift. |
| `excluded_readings` | `Excluded readings` | Days whose reading the check skipped: outside 35.0–37.8 °C, excluded by the owner, or tagged Illness, Sleep disruption or Alcohol. |
| `new_thermometer_cycle_day` | `New thermometer (cycle day)` | First day marked as a new thermometer; `0` / empty when none. |
| `last_peak_mucus_cycle_day` | `Last peak-type mucus (cycle day)` | Last day recording a wet sensation or stretchy appearance; `0` / empty when none. |

## Summary Export

```http
GET /api/v1/exports/summary?from=2026-01-01&to=2026-05-31
Cookie: ovumcy_auth=...
```

Response is JSON (not a file download), used by the Settings UI before showing the full export buttons:

```json
{
  "total_entries": 142,
  "has_data": true,
  "date_from": "2025-09-01",
  "date_to": "2026-05-17"
}
```

All four keys are always present. `date_from`/`date_to` report the **extent of the data found**, not the requested range: they are the earliest and latest logged day inside it, so an unbounded query with logs still returns concrete dates. They are empty strings exactly when the range holds no entries at all (alongside `has_data: false` and `total_entries: 0`).

## Import (restore)

`POST /api/v1/imports/json` restores a prior JSON export back into the current account. It is the inverse of `GET /api/v1/exports/json` and consumes the shape documented above (`exported_at` is ignored on import).

Request: `Content-Type: application/json`, body = the raw export file; any other declared type, or none, is refused with `415 unsupported_media_type` before the body is parsed. Requires the `owner` role, a valid auth session, and a CSRF token in the `X-CSRF-Token` header — it is state-mutating, unlike the GET exports.

The restore form in Settings takes only a file whose name ends in `.json`, in any letter case, and refuses any other before sending it. The names the exports above are saved under pass, a browser's `(1)` for a second copy included. The request carries no file name, so the endpoint has none to check.

The restore is **additive**: each entry creates its day only if the account does not already have a record of its own for that calendar day. A day a person recorded is never overwritten or deleted, so no re-authentication is required at all (contrast clear-data / delete-account, which always cost one), and re-importing the same file is safe and idempotent.

A day nobody recorded gives its place to the file's. That is a period day the auto-fill added and nobody has saved since, and the day of the last period's start that was entered in the setup or in Settings, as long as nobody has saved that day either. So the details of the last period come back also when the setup was finished before the restore. The start itself stays, and where the file has no period on that day, the day stays as the account has it. A day of the file that says no more than the one in the account is skipped. A period day written by a release before migration 042 does not say who wrote it, and is kept.

A `date` is read as a plain calendar date, whatever the account's time zone: a day saved under a date that zone skipped (`Pacific/Apia` had no 2011-12-30) comes back under that date, although such a day cannot be entered by hand. While the account is read in that zone, the day cannot be opened, changed or deleted on its own either; clearing the data removes it.

Every field is re-validated and sanitized server-side (the file is untrusted input): a record naming a word outside a field's vocabulary (`flow`, `sex_activity`, `cervical_mucus`, `mucus_sensation`, `mucus_appearance`, `pregnancy_test`, `lh_test`, `bbt_site`, `cycle_factors`) is rejected as a whole, so its day can still be restored from a corrected file (`cervical_mucus` is judged only where it is read, in a record without `mucus_sensation` and `mucus_appearance`); an out-of-range mood or temperature is dropped from its day, `notes` is length-capped, and `cycle_start`/`is_uncertain` are cleared on non-period days. Every other `cycle_start` comes back as the file has it, with its `is_uncertain`, also when one period of the file holds two of them. Only a period in which the account already has a start keeps that one: the file's starts in it are dropped with their `is_uncertain`, and their days are restored and counted in `adjusted`. Built-in symptom flags map back to the owner's own catalog; names in `other_symptoms` are matched to existing symptoms or created as custom symptoms. A name the custom-symptom rules refuse (too long, invalid characters, a built-in name) is dropped from its day; any other failure to create one fails the whole restore. All writes are scoped to the session owner.

The symptoms in `custom_symptoms` are created with their icon and colour, and hidden when the file says so, also when no day names them or the account already has every day of the file. One the account already has under that name, in any letter case and a built-in one included, stays as it is. The list is held to the rules of the symptom form: a symptom whose name they refuse is left out without a count in the answer, a missing or refused icon or colour becomes the standard one, and of a repeated name the first counts. A file without the list restores as it always did: a name in `other_symptoms` that the account lacks is created with the standard icon and colour, in view.

Response `200`:

```json
{ "ok": true, "added": 128, "skipped": 14, "rejected": 0, "adjusted": 0 }
```

- `added` — days written from the file: created, or put in the place of a day nobody recorded.
- `skipped` — days the account already had a record of, left untouched.
- `rejected` — day records dropped without writing: a malformed date or one outside 1900-01-01 to 9999-12-30, a word outside a field's vocabulary, or a second record for the same day.
- `adjusted` — days among `added` that were written with a value dropped or cut: an out-of-range value, a temperature detail with no reading, a period-only mark on a non-period day, a cycle start in a period where the account already has one, a refused custom-symptom name, or notes over 2000 characters.

### Size limits

The caps below bound a restore. The first two surface as **two different 413 keys** — a client keying on the error string needs both:

| Cap | Value | Error |
| --- | --- | --- |
| Request body | **16 MiB** | `413 request_too_large`, enforced at the transport layer before the handler runs — the import service never sees the bytes. The restore is the only route with this cap; every other request body is capped at 256 KiB. Applies to the body as the server reads it, decompressed size included; see below. |
| Entries per file | **20 000** | `413 import file too large`. Enforced by the import service on the parsed payload. The same cap holds for the items of `custom_symptoms`. |
| Stored days per account | **20 000** | `400 import file exceeds the day limit`. Counts the days the account already holds plus the days the restore would add. The same limit holds for a day added by hand (`400 stored day limit reached`). The whole file is refused and nothing is restored. An account that already holds more keeps every day and can edit, delete and export them; only new days are refused until it is under the limit again. |
| Custom symptoms per account | **200** | `400 import file names too many new symptoms`. Counts the custom symptoms the account already holds, hidden ones included, plus the distinct names it does not have yet in `custom_symptoms` and in the `other_symptoms` of the days the restore would add. The same limit holds for a symptom added in Settings. The whole file is refused and nothing is restored — a day is never restored without the symptoms its record names. |

Which cap a file meets first depends on its layout. Ovumcy's own export is indented and takes roughly 1 KB per day before notes, so a very long history can reach the body limit before the entry cap. Re-serializing the file without indentation brings it back under.

**An account with more than 200 custom symptoms cannot move to another account by JSON.** It may have that many from an earlier release and keeps them, but its export lists them all, so a restore into an empty account is refused. Such a history moves to another server only with a [copy of the whole database](self-hosted.md#backup-and-restore-contract).

**A history of more than 20 000 days cannot move to another account by JSON.** The account that already holds it keeps every day and can export them all, but a restore of that file is refused whole. Such a history moves to another server only with a [copy of the whole database](self-hosted.md#backup-and-restore-contract).

**A long export is not a snapshot of one moment.** It is read part by part while it is sent, so a day saved or deleted during the download may or may not be in the file. Symptoms are read once, when the download begins: one renamed meanwhile keeps its earlier name in the whole file, `custom_symptoms` has the icon, colour and hidden state of that moment, and one created meanwhile comes under its own name in its days but is not in the list. If the new one took a name that was in use when the download began, the download breaks off instead of giving two symptoms one name; start it again. For a file that holds everything, make no edits until the download has finished.

**Compressed requests (`Content-Encoding: gzip`/`deflate`/`br`/`zstd`) are bounded by the same 16 MiB, applied twice.** The raw bytes on the wire are capped regardless of encoding, so a compressed body that is itself over 16 MiB is refused while the request is read. A well-compressed body can stay under that on the wire and still expand past 16 MiB, so the cap is applied a second time to the **decompressed** stream, and a body that crosses it is refused there too. Either way the answer is the same `413 request_too_large` and the restore never starts: the import service is never handed a partial or substituted payload, so an oversized upload is never reported as a malformed file. Uncompressed requests only ever meet the first check — their wire size and parsed size are the same number. Every other route holds a compressed body to its own 256 KiB the same two ways, and so does a restore sent without a valid session (a cookie that merely carries the session cookie's name, or an expired one, does not count), so a small compressed upload cannot expand to the restore's 16 MiB anywhere else.

**A restore without a valid session is told to sign in, not that its file is too large.** Past 256 KiB it is answered `401 unauthorized` before its body is read, as long as its declared length is within 16 MiB. The server then closes the connection, so a client that is still sending may see a broken connection instead of the answer. Sent in chunks with no length, such a restore gets `413 request_too_large`.

Error responses use stable, PII-free keys: `415 unsupported_media_type`, `400 invalid import file` (not valid JSON, or a field of the wrong JSON type; nothing is restored), `400 import file records a future day`, `400 import file names too many new symptoms`, `400 import file exceeds the day limit`, the two 413s above, `429 too many requests`, and `500 failed to import data` — which a storage failure while creating a custom symptom also answers, with the whole restore rolled back.

**The server takes two large restores at a time, one per account.** Large means past 256 KiB, compressed, or sent without a declared length. A further one is answered `429` (`too many requests`, `Retry-After: 30`) before its body is read, and nothing is restored; send it again once the other has finished. One sent in chunks with no length gets `413 request_too_large` instead, because the server cannot tell it from a file past 16 MiB. One that breaks off between two chunks may keep its place for up to two minutes. A smaller file sent as it is never waits.

### Writing a file by hand

The endpoint reads no other tracker's export format (see [issue #116](https://github.com/ovumcy/ovumcy-web/issues/116)). History from another app or device can still be brought in by converting it into the JSON shape above and restoring that file. The [stability rules](#stability) below cover this shape, so a converter written for it keeps working across minor and patch releases.

Only `date` is required. Every other field may be left out, `exported_at` and `symptoms` included: a missing field is read as its neutral value (not a period day, flow `none`, no temperature). Keys the format does not define are ignored. A minimal file:

```json
{
  "entries": [
    { "date": "2026-03-02", "period": true, "flow": "medium" },
    { "date": "2026-03-03", "period": true, "flow": "light", "bbt": 36.45 },
    { "date": "2026-03-14", "bbt": 36.7, "cervical_mucus": "eggwhite", "notes": "from another tracker" }
  ]
}
```

When converting:

- `bbt` is always Celsius: convert Fahrenheit readings first, `(°F − 32) × 5 / 9`. A reading outside 34.0–43.0 °C is read as "not measured", and the rest of the day still imports.
- `flow` counts only on a day with `"period": true`; on any other day it is stored as `none`.
- A date may appear once per file. A second record for the same date is counted in `rejected` and not written.
- A period or a pregnancy-test result dated more than two days past today refuses the whole file, as the day form refuses such a save.
- The restore never overwrites a day you filled in, only the bare days that setup or the period tick added. Restore the converted file before logging those days by hand, or the hand-logged days win.
- There is no field for where a day came from; put the source in `notes` to keep it.

## Stability

The JSON entry shape and CSV columns are stable across Ovumcy patch and minor releases. Breaking changes (renaming or removing a field, changing the value vocabulary, reordering CSV columns) ship in a major release with a migration note in `CHANGELOG.md`. Adding a new field to the JSON entry or a new column at the end of the CSV is non-breaking and does not trigger a major bump.

The wrapping JSON shape (`exported_at` / `entries` and the optional `last_period_start`, `custom_symptoms` and `cycles`) follows the same rule.
