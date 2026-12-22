### Security

- New recovery codes are longer: `OVUM-` plus seven groups of four (140 bits) instead of three. A code you already hold keeps working until it is used or regenerated. An older release refuses a new code as malformed; after a downgrade, regenerate it in Settings or run `ovumcy reset-password <email> --full`.
