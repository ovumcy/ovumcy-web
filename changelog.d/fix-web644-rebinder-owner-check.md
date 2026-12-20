### Security

- **The start-time field rebind no longer seals a copied legacy two-factor secret to a second account.** A legacy ciphertext held by more than one account is left untouched in every row, and the start log now says when a stored value is bound to another account (a possible transplant) instead of reporting it as unreadable with the current `SECRET_KEY`.
