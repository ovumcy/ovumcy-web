### Fixed

- **Closing a page right after changing your mind keeps the last value.** If a day was still being
  saved when you put the old value back and closed the tab, the two saves could reach the server in
  reverse order and leave the value you had taken back. The page now numbers its saves, and one that
  arrives after a later one writes nothing, however many of them went unanswered. This also covers
  "Clear today" and deleting a day while a save is on its way. The server remembers the order for five
  minutes: running several server processes on one database, restarting the server between two requests,
  or a request that arrives later than that can still let the older one through.
