### Fixed

- Export with the range left as the page opened, or set to "All time", now downloads the whole diary, including days added or restored since the page was loaded and days dated after today. The summary under the buttons describes the same selection.
- Sending a reminder's label is now tied to the webhook host: changing the host or removing the destination, on the settings page or with `ovumcy webhook set`, turns it off for every reminder. Turn it on again where you want it. Another path on the same host keeps it.
- A settings page opened for one account no longer shows or downloads the export of another account signed in since in the same browser; it says so and asks for a reload.
- Restoring a file no longer brings back a period start you had taken off: when the account already has that day without a period, the day and its start stay as they are.
