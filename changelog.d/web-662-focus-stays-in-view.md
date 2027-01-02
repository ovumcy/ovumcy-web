### Fixed

- **The keyboard focus stays in sight.** Going back up a page with Shift+Tab, the focused control came to rest under the sticky header, and between 641 and 1023 pixels under the settings index as well. It now stops below them.
- **A button that switches itself off no longer loses the focus.** Saving or discarding in the settings, exporting or restoring a file, reaching the last month when setting up an account and copying a code over plain http all dropped the keyboard focus to the top of the page. The button now keeps it, is announced as unavailable and does nothing until it is available again.
