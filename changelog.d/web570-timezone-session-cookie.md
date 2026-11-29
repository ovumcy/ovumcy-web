### Changed

- **The `ovumcy_tz` timezone cookie now ends with the browser session.** It used to be kept for a year, although the zone is stored on the account and the cookie is only a fallback, so on a shared browser it outlived the session and revealed which region the app was used from. A page shown while signed out also drops the tab's record of the last timezone sync.
