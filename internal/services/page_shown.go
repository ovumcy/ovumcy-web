package services

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
)

// What a page was shown.
//
// A rendered form carries a fingerprint of the stored content it showed, and a
// write made from that page sends it back. The write recomputes the fingerprint
// inside its own transaction and refuses, writing nothing, when the two differ:
// an outdated page cannot overwrite, remove or change the meaning of data it
// never showed. The field is optional: a write without it is judged as before,
// which is what an API caller that rendered no page gets.
//
// The fingerprint is opaque to the client. A value the page must not repeat (a
// secret) is fingerprinted by its stored version or a keyed digest, never by
// the value itself.

// ShownDigest is the fingerprint of content, which must marshal to JSON.
func ShownDigest(content any) string {
	encoded, err := json.Marshal(content)
	if err != nil {
		// Unreachable for the plain structs fingerprinted here. An empty
		// fingerprint matches no rendered one, so it refuses rather than passes.
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:8])
}

// ShownHolds reports whether a write that sent may replace content whose
// fingerprint is current now: it sent none, or it saw exactly this content.
func ShownHolds(sent string, current string) bool {
	return sent == "" || sent == current
}
