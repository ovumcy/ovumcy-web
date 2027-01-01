# The day form: its states

A day is edited in two places: the journal on the dashboard (today) and the day
editor on the calendar (any day). Both write the same record through the same
endpoint (`PATCH /api/v1/days/{date}`), so both are held to one table. A change to
either form names the row it touches.

Three things are kept in the page for each form, and nowhere else. No entry is ever
written to browser storage.

- **The text**: what the fields hold now.
- **The base**: what the server last said it holds, as rendered or as the last
  accepted save left it. A save names only the fields that differ from the base, each
  beside its base value, and that is how the server notices a change made elsewhere.
- **The open saves**: each request on the wire, its number and the entries it
  carries. An answer older than the one the base came from changes nothing.

Text that differs from the base is unsaved. That comparison is the rule; a flag may
only say why a save is not under way.

## The states

| State | What the person sees | What the page holds | What ends it |
|---|---|---|---|
| **Loaded** | The stored day. No status. | Text equals base. | An edit. |
| **Edited** | Their text. The status line keeps its last message until the next save. | Text differs from the base. | Dashboard: two seconds pass, or Enter. Calendar: Save, or Enter. |
| **Waiting** | As "edited". | Text newer than the open save, or a value the page will not send (a temperature out of range, which the field says). | The open save is answered; the value is corrected. |
| **Sent** | Dashboard: "Saving". Calendar: the Save button is busy. | One open save with its entries. The base has not moved. | An answer, or its absence. |
| **Saved** | "Saved", from Ovumcy's own answer only. The dashboard offers one step back. | The entries of that save are the base. Text typed since is "edited". | An edit. |
| **Refused** | Ovumcy's reason and "Try again"; a sign-in link where the session ended; no retry where another account is signed in. | Text untouched, base unmoved. Nothing is sent again by itself. | Retry, or a further edit. |
| **Conflict** | The day changed elsewhere: "Keep mine" or "Take theirs". | Text untouched, base unmoved. | The choice: the day is read again and becomes the base. Keep mine then saves. |
| **No answer** | "Couldn't save. Your entry is still here." and "Try again". | Text untouched, base unmoved. The save stays open: it may still arrive, and the next one replaces it. | Retry, or a further edit. |
| **Leaving** | A question, if text would be lost or its fate is unknown. | See below. | The page goes, or the person stays and everything is as it was. |

A browser without JavaScript sends the whole form and gets a page back; a refused
save there returns the entry on the refusal page.

## Where the two forms differ, and which is right

| | Dashboard | Calendar | Right |
|---|---|---|---|
| When it saves | By itself, two seconds after the last edit. | When Save is pressed. | Both. The journal is jotted in through the day; the calendar corrects a past day, where a stray touch must not count. |
| Leaving with unsaved text | Sends the newest text with the page. Asks only if a save was refused, is open, or the text is not sent yet. | Sends again only a save that was pressed. Asks about everything else. | Both, for the same reason. |
| One step back | Offered after a save. | None: nothing is saved before the press. | Both. |
| After "Take theirs" with other edits in the form | Saves them. | Leaves them for Save. | Both. |
| A refused save sent with Enter | The form counts as having nothing to save, though the text is not stored. | The form still counts as unsaved. | Calendar. Text that differs from the base is unsaved, whatever key sent it. |
| A retry that is accepted after a save sent with Enter got no answer | The first save goes on counting as open. The page asks before leaving and does not move on to the new day. | The form is clean. | Calendar. An accepted newer save settles the older one. |
| Order of the fields | Today's quick actions first; rarer fields under "More". | All fields in one column. | Both: the order follows what each page is for. |

The last two differences in behaviour have one cause. The dashboard has two ways to
send the same form: its own save, and the plain form submission that Enter starts.
Each keeps its own notes about what is open.

## Who decides what

| Question | Decided in |
|---|---|
| Which fields a save names | `dayPatchEntries` |
| Whether the text differs from the base | `dayTextDiffers` |
| Whether a save is open | `daySaveOpen` |
| Whether the text may be sent by itself | `daySaveMayGoByItself` |
| What an accepted answer changes | `acceptDaySaveAnswer` |
| Whether an answer is still the newest | `acceptDaySaveSequence` |
| In which order the server takes this page's saves | `stampDaySave`, sent as `save_order` |
| What a refusal looks like | `renderDaySaveFailure` |
| What a conflict choice does | `applyDaySaveConflictChoice` |

Regression: `day-save-sequences.test.mjs` plays generated orders of these states over
two pages; `day-save-conflict.test.mjs`, `day-save-order.test.mjs` and
`e2e/day-save-truth.spec.ts` hold the single rows.
