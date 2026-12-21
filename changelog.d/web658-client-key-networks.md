### Security

- **The IPv6 `/56` and `/48` attempt limits on password sign-in and the password-reset start now apply.** In v3.0.0 they never engaged, because the client key they are derived from arrives as a `/64` prefix and was read as an address. The per-`/64` limit and the per-account ceiling worked, so guessing at one account stayed bounded; failures spread over many accounts from many `/64`s of one allocation did not. An IPv6 `/64` also keeps its failure count after a successful sign-in, as the policy documents. IPv4 clients are unaffected, and no limit or window changes.
