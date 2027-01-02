### Fixed

- **A save through the API no longer uses up the notice about a long period.** The notice is given once per
  cycle, in the answer to a save made on a page. A `PUT` or `PATCH` of a day that is answered with JSON does
  not carry it, yet counted it as given, so the pages stayed silent for the rest of that cycle. It now stays
  pending until an answer shows it.
