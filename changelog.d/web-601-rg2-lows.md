### Fixed

- **A background save refused because the session was revoked mid-request no longer reads as saved.** The page's own fetches (the timezone sync, the one-time tip record) send no `text/html` Accept, so they now get `401 {"error":"unauthorized"}` instead of a redirect to the sign-in page that the fetch followed to a `200`. HTMX and plain-form requests still go to the sign-in page.
- **A late onboarding step can no longer overwrite a finished account.** A step 1 or step 2 submitted from a second tab after onboarding completed used to rewrite the cycle settings, and could clear the last period start. The step now writes only while onboarding is open; a late one writes nothing and lands on the dashboard.
