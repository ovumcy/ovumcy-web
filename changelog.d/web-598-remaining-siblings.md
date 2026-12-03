### Security

- **Calendar links, webhook settings and onboarding no longer outlive a data wipe.** Creating or rotating a calendar subscription link, saving webhook settings, and the onboarding steps now run under the same session check as day saves, so a request signed in before "Clear all data" can no longer re-arm a calendar feed or a webhook endpoint, or bring onboarding answers back, after the wipe. Such a request now answers as a signed-out session (401).
