### Internal

- **CI runs the browser tests of provider sign-in.** They cover sign-in beside a local password, through the provider only, with the e-mail taken from the provider's UserInfo endpoint, and with the provider out of reach. A step fails when no test of the case it names ran; before, these tests were skipped in a green job.
