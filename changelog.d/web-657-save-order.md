### Fixed

- **Closing a page right after changing your mind keeps the last value.** If a day was still being
  saved when you put the old value back and closed the tab, the two saves could reach the server in
  reverse order and leave the value you had taken back. The page now says which save the last one
  replaces, and a replaced save that arrives late writes nothing. This also covers "Clear today" and
  deleting a day while a save is on its way. Running several server processes on one database, or
  restarting the server between the two requests, can still let the older one through.
