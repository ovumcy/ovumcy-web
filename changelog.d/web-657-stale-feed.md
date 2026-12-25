### Fixed

- **A Settings page left open no longer replaces the calendar link.** "Create" and "Rotate" pressed on a page
  that shows an older state are refused when another link has been created, or the link removed, since: no link
  is made, old detail options are not brought back, and the card shows the current state. The two requests take
  an optional `shown_feed` field and answer 409 `calendar feed changed elsewhere`; a script that does not send
  it is handled as before.
- **Taking a tick back while the day is still saving is no longer lost when the page closes.** The dashboard's
  last request now names every field the open save is writing, so a box un-ticked or a reading cleared in that
  moment is stored that way.
