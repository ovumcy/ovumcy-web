### Fixed

- **A mistyped date no longer erases the start of the last period.** In the cycle settings a day such as 45 was sent as an empty date: the page said the settings were updated, and the stored start was gone. The form now stays unsent, says what is wrong and puts the cursor in the field. Emptying the field still clears the start.
