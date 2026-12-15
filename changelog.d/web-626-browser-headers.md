### Security

- **Tighter browser headers.** The sign-out answer sends `Clear-Site-Data: "cache"`, so the browser drops cached pages and assets of the ended session (the next visit downloads the static files again); the CSP now says `base-uri 'none'`; `Permissions-Policy` denies fourteen more browser features the app never uses (fullscreen, autoplay, WebAuthn, display capture and others); a `/static` file asked for with a trailing slash answers 404; SVG files declare `charset=utf-8` (WEB-626).
