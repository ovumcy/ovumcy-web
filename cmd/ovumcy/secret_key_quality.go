package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"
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

// maxWeakPeriod bounds isPeriodic: the test harnesses' key is a 16-character
// hex unit repeated twice, and the rule must keep accepting it.
const maxWeakPeriod = 15

// isPeriodic reports whether secret is a unit of at most maxWeakPeriod
// characters repeated, the shape ("0123456789" x 4) the distinct-character
// floor alone lets through.
func isPeriodic(secret string) bool {
	for period := 1; period <= maxWeakPeriod && period <= len(secret)/2; period++ {
		if len(secret)%period == 0 && strings.Repeat(secret[:period], len(secret)/period) == secret {
			return true
		}
	}
	return false
}
