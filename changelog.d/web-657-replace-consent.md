### Fixed

- **The question about replacing a cycle start names every start it replaces.** It named one date, while the
  new mark could clear several starts of the same period, uncertain ones included. An answer also still
  counted when the starts had changed after the question was opened. Now the question lists all of them and
  the mark clears exactly those; if they have changed, nothing is written and the page asks again with the
  current dates. A script that sends only `replace_existing=true` replaces a single start; when there are
  more, it gets `409` until it names them in the new `replace_dates` field.
