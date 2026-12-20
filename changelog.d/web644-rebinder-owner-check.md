### Security

- **The start-time field rebind no longer seals a copied legacy two-factor secret to a second account.** A legacy ciphertext whose secret another account also holds (converted or not, in any encoding) is left untouched, and the start log says when a stored value is bound to another account or column (a possible transplant) instead of reporting it as unreadable with the current `SECRET_KEY`, names the owner id of each refused row, and says when its search was cut short. The upgrade notes say how to clear the affected accounts.
