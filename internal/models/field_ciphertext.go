package models

// The columns that hold field-level ciphertext (security.EncryptField). The
// boot-time rebinder walks exactly these; a source scan in the services
// package fails when an EncryptField call site has no entry among them.
const (
	FieldColumnTOTPSecret            = "users.totp_secret"                // #nosec G101 -- a column name, not a credential.
	FieldColumnWebhookURL            = "users.webhook_url"
	FieldColumnOIDCLogoutIDTokenHint = "oidc_logout_states.id_token_hint" // #nosec G101 -- a column name, not a credential.
)

// FieldCiphertextRow is one stored ciphertext with the owner it must be bound
// to. RowKey is the row's own identity within its table (the user id, or the
// logout state's session id) and doubles as the keyset cursor. It never
// reaches a log.
type FieldCiphertextRow struct {
	RowKey  string
	OwnerID uint
	Value   string
}
