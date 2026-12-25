### Fixed

- **Closing the dashboard during a save keeps newer entries.** Un-ticking the period or clearing the temperature while the previous save was still on its way could remove a cycle start or measurement details entered elsewhere in the meantime. Such a change is now refused, unless the save on its way changes the same thing.
- **Clearing a temperature keeps a newer exclusion.** A page that did not show that the reading had since been excluded can no longer clear it.
- **A reminder label allowed for one webhook address is not allowed for another.** When the notifications card is redrawn with a changed address, a label box you ticked for the old one is unticked and says so; the typed text stays.
- **Settings tells apart two start dates around a skipped day.** In a time zone that once skipped a whole day, such as Pacific/Apia in December 2011, an outdated Settings page could replace a period start saved since.
- **Text typed during an undo is kept.** When the undo of a first entry removes the day, anything typed meanwhile is saved before the page reloads.
