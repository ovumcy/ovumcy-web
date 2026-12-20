package main

import (
	"crypto/subtle"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/ovumcy/ovumcy-web/internal/security"
)

// minSecretKeyDistinctRunes is the diversity floor below which a SECRET_KEY
// draws a boot warning (OVW-013). `openssl rand -hex 32` yields 64 characters
// over 16 symbols; a 32-character hex key such as the test harnesses' carries
// 16. Repeats like 32 x "a" or "ovumcy-" x 5 fall far below it.
const minSecretKeyDistinctRunes = 10

// secretKeyWarnings reports what a boot should warn about in an accepted
// SECRET_KEY: low character diversity, and a SECRET_KEY_FILE readable or
// writable beyond its owner. Warnings, not refusals: an existing instance's
// key seals its cookies and encrypted columns, so refusing it would strand
// the data it protects. The key value never appears in a warning.
func secretKeyWarnings(secret, keyFilePath string) []string {
	var warnings []string
	distinct := make(map[rune]struct{})
	for _, r := range secret {
		distinct[r] = struct{}{}
	}
	if len(distinct) < minSecretKeyDistinctRunes || isPeriodic(secret) {
		warnings = append(warnings, fmt.Sprintf("WARNING: SECRET_KEY has only %d distinct characters or repeats a short pattern — a low-entropy key lets anyone holding a sealed cookie or an encrypted TOTP secret guess it offline. Generate one with `openssl rand -hex 32`; read \"Secret Handling and Rotation\" in docs/self-hosted.md first, since a rotation also revokes sessions and disarms what the old key sealed.", len(distinct)))
	}
	if keyFilePath != "" && runtime.GOOS != "windows" {
		if info, err := os.Stat(keyFilePath); err == nil && info.Mode().Perm()&0o077 != 0 {
			warnings = append(warnings, fmt.Sprintf("WARNING: SECRET_KEY_FILE has mode %04o — other local users can read or change the instance key. Restrict it to its owner (chmod 600; `mode: 0400` on a Compose/Swarm secret; `defaultMode: 0400` on a Kubernetes secret volume).", info.Mode().Perm()))
		}
	}
	return warnings
}

// secretKeyFileInUse names the SECRET_KEY_FILE path when it, not SECRET_KEY,
// supplied the key (SECRET_KEY wins when both are set).
func secretKeyFileInUse() string {
	if strings.TrimSpace(os.Getenv("SECRET_KEY")) != "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv("SECRET_KEY_FILE"))
}

// secretKeySourceConflictWarning reports the one boot state where the key in
// use is not the key the operator may expect: SECRET_KEY and SECRET_KEY_FILE
// are both set and hold different keys. SECRET_KEY wins, so removing it later
// switches the instance to the file's key, which ends every session and leaves
// the TOTP secrets and webhook URLs sealed under the old key unreadable. The
// comparison is constant time, and the warning names neither key, a prefix of
// either, nor a digest. A file that cannot be read, or equal keys, warn nothing.
func secretKeySourceConflictWarning(envKey, keyFilePath string) string {
	if envKey == "" || keyFilePath == "" {
		return ""
	}
	content, err := security.ReadBoundedRegularFile(keyFilePath, "SECRET_KEY_FILE", maxSecretKeyFileBytes)
	if err != nil {
		return ""
	}
	fileKey := strings.TrimSpace(string(content))
	if subtle.ConstantTimeCompare([]byte(envKey), []byte(fileKey)) == 1 {
		return ""
	}
	return "WARNING: SECRET_KEY and SECRET_KEY_FILE are both set and hold different keys. SECRET_KEY is in use and SECRET_KEY_FILE is ignored. If you remove SECRET_KEY, the instance switches to the key in SECRET_KEY_FILE: every session ends, and the TOTP secrets and webhook URLs sealed under the current key can no longer be read. Make both name the same key, or unset the one you do not mean to use, deliberately (see \"Secret Handling and Rotation\" in docs/self-hosted.md)."
}

// maxWeakPeriod bounds isPeriodic for a short key: the test harnesses' key is
// a 16-character hex unit repeated twice, and the rule must keep accepting it.
const maxWeakPeriod = 15

// fullLengthSecretKey is the length (`openssl rand -hex 32`) from which any
// repetition at all is weak: a key of this length that is one unit repeated
// (16 x 4, 32 x 2) carries only the unit's entropy, however long the unit.
const fullLengthSecretKey = 64

// isPeriodic reports whether secret is a repeated unit, the shape
// ("0123456789" x 4) the distinct-character floor alone lets through: a unit
// of at most maxWeakPeriod characters, or a unit of any length in a key of
// fullLengthSecretKey characters or more.
func isPeriodic(secret string) bool {
	maxPeriod := maxWeakPeriod
	if len(secret) >= fullLengthSecretKey {
		maxPeriod = len(secret) / 2
	}
	for period := 1; period <= maxPeriod && period <= len(secret)/2; period++ {
		if len(secret)%period == 0 && strings.Repeat(secret[:period], len(secret)/period) == secret {
			return true
		}
	}
	return false
}
