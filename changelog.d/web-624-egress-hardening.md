### Added
- **`PUBLIC_BASE_URL` pins the calendar-feed subscribe URL to your own origin.** When set (for example `https://ovumcy.example.com`), the subscribe URL shown in Settings is built from it instead of the request's host, so a proxy that passes a client-supplied host through can no longer change the host that URL names. Unset, nothing changes. docs/self-hosted.md lists the accepted form.

### Security
- **More cloud metadata addresses are refused for webhooks.** Azure WireServer (`168.63.129.16`) is now refused in every mode, and Oracle Cloud (`192.0.0.192`) and Alibaba Cloud (`100.100.100.200`) metadata stay refused with `WEBHOOK_BLOCK_PRIVATE_ADDRESSES` off, alongside `169.254.0.0/16`.
