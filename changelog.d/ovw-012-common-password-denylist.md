### Security
- **Common passwords are refused.** A password that meets the composition rule but is one of the most reused (`Password1`, `Qwerty123`, `Welcome1`, …) is now refused at registration, password reset, password change and `ovumcy` owner creation, with its own message instead of the composition one. Existing passwords are not affected until they are changed (OVW-012).
