package security

import (
	"crypto/subtle"
	"encoding/base32"
	"strings"
)

// SetupCodeKeyLabel is the HKDF info label of the code that a server with no
// account asks for before the web sign-up creates the first one. The label is
// the code's only identity: changing it changes the code of every server.
const SetupCodeKeyLabel = "ovumcy.setup-code.v1" // #nosec G101 -- public HKDF info label, not a secret; the key material is SECRET_KEY.

const (
	// setupCodeBytes is 80 bits: sixteen base32 characters, short enough to type
	// and far past guessing under the sign-up rate limit.
	setupCodeBytes     = 10
	setupCodeGroupSize = 4
)

// SetupCode returns the setup code of the server that runs under secretKey, in
// groups of four. Nothing is stored: the same key always gives the same code.
func SetupCode(secretKey []byte) (string, error) {
	key, err := DeriveTokenSigningKey(secretKey, SetupCodeKeyLabel)
	if err != nil {
		return "", err
	}
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(key[:setupCodeBytes])
	groups := make([]string, 0, len(encoded)/setupCodeGroupSize)
	for start := 0; start < len(encoded); start += setupCodeGroupSize {
		groups = append(groups, encoded[start:start+setupCodeGroupSize])
	}
	return strings.Join(groups, "-"), nil
}

// SetupCodeMatches compares a typed code in constant time. Letter case, spaces
// and dashes do not count. A server with no key matches nothing.
func SetupCodeMatches(secretKey []byte, typed string) bool {
	want, err := SetupCode(secretKey)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(foldSetupCode(want)), []byte(foldSetupCode(typed))) == 1
}

func foldSetupCode(code string) string {
	return strings.ToUpper(strings.NewReplacer("-", "", " ", "", "\t", "", "\r", "", "\n", "").Replace(code))
}
