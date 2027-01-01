### Fixed

- **Long lines in the calendar feed are one character shorter.** The feed breaks long text into lines of 75 bytes, the most the calendar format (RFC 5545) allows, and did not count the space each continued line starts with, so those lines were 76 bytes long. The text a calendar shows is the same.

### Internal

- The patch coverage gate refuses to answer when the profile does not list a changed file that has statements; it took such a file for one with nothing to cover. Merging the coverage of the test lanes refuses a lane that measured nothing.
- The browser test runner no longer hangs, or ends as passed, when the server under test was killed by a signal.
