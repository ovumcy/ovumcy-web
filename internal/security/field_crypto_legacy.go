package security

import "errors"

// OpenLegacyUnboundField opens a field ciphertext sealed WITHOUT aad binding,
// the format early releases wrote to users.totp_secret (the only column any
// release wrote unbound; users.webhook_url and oidc_logout_states.id_token_hint
// were bound from their first sealed release). It exists for one caller: the boot-time
// field ciphertext rebinder, which decrypts such a value once in order to seal
// it again under its row's aad. A source scan pins that no other non-test file
// references it. A value sealed with an aad does not open here, so a bound row
// is never mistaken for a legacy one.
func OpenLegacyUnboundField(encoded string, secretKey []byte) (string, error) {
	if len(secretKey) == 0 {
		return "", errors.New("field crypto: secret key is required")
	}
	return openFieldCiphertext(encoded, secretKey, nil)
}
