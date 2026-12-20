### Security
- **Rate limits now count an IPv6 client by its /64.** A client holding a whole /64 could draw a fresh address per request and get a fresh budget each time from the edge rate limiters and the per-client sign-in and second-factor attempt buckets. IPv4 clients are unchanged.
