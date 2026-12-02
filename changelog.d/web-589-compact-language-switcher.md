### Changed

- **Compact language switcher.** The sign-in, registration and onboarding header shows one button
  with the active language and opens a list of languages by their own names, instead of a row with
  a button per language. It works without JavaScript (the list is a native disclosure that posts
  `/lang`), closes on Escape or a click outside, and a screen reader hears the language in use.
