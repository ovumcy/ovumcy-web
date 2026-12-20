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
		warnings = append(warnings, fmt.Sprintf("WARNING: SECRET_KEY has only %d distinct characters or repeats one block — a low-entropy key lets anyone holding a sealed cookie or an encrypted TOTP secret guess it offline. Generate one with `openssl rand -hex 32`; read \"Secret Handling and Rotation\" in docs/self-hosted.md first, since a rotation also revokes sessions and disarms what the old key sealed.", len(distinct)))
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

// isPeriodic reports whether secret is a repeated unit, the shape
// ("0123456789" x 4) the distinct-character floor alone lets through. The
// longest border of the whole key comes from the prefix function (its smallest
// period is n minus that border), so a partial tail (a 16-byte unit three times
// plus one byte) counts. A key is flagged when that border is at least half its
// length: the unit has repeated and the repeat covers half the key. No length is
// exempt; the test harnesses use a non-repeating key.
func isPeriodic(secret string) bool {
	n := len(secret)
	if n < 2 {
		return false
	}
	prefix := make([]int, n)
	for i := 1; i < n; i++ {
		k := prefix[i-1]
		for k > 0 && secret[i] != secret[k] {
			k = prefix[k-1]
		}
		if secret[i] == secret[k] {
			k++
		}
		prefix[i] = k
	}
	return prefix[n-1] >= n/2
}
