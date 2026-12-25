### Fixed

- **Undo leaves unsaved typing alone.** Undoing a saved step no longer erases a note or another field typed since and not yet saved, and an undo that fails puts the step back instead of leaving a blanked form.
- **Enter in a journal field keeps later edits.** A change made while that save was still on its way is now saved too, instead of being forgotten when the answer arrived.
- **The calendar day panel follows the last day you opened.** A slow answer for an earlier day no longer replaces it, and it asks before replacing text typed while the day was loading.
- **A reload the page asks for no longer takes new typing silently.** Text typed in a calendar day while a cycle start was being marked, or while another request ran after the language changed elsewhere, now brings up the leave question.
