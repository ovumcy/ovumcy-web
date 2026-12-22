package main

import (
	"crypto/subtle"
	"fmt"
	"log"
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

// secretKeyWeakness says why an accepted SECRET_KEY is too weak, or "" when
// nothing shows that it is: fewer than 32 characters of text in a UTF-16 file,
// low character diversity, or a repeated block. It never holds the key value.
func secretKeyWeakness(secret string) string {
	// A UTF-16 file passes the byte floor at half its decoded length.
	if textLength, isUTF16 := utf16TextLength(secret); isUTF16 && textLength < 32 {
		return fmt.Sprintf("comes from a UTF-16 file and carries %d characters of text, below the 32 character floor: its effective strength is lower than the floor allows", textLength)
	}
	distinct := make(map[rune]struct{})
	for _, r := range secret {
		distinct[r] = struct{}{}
	}
	if len(distinct) < minSecretKeyDistinctRunes || isPeriodic(secret) {
		return fmt.Sprintf("has only %d distinct characters or repeats one block", len(distinct))
	}
	return ""
}

// secretKeyWeaknessWarning is what a start prints about a weak key it accepts.
// A server that already ran is never refused: its key seals its cookies and
// encrypted columns, so a refusal would strand the data it protects.
// refuseWeakKeyOnNewServer covers a new one.
func secretKeyWeaknessWarning(secret string) string {
	weakness := secretKeyWeakness(secret)
	if weakness == "" {
		return ""
	}
	return "WARNING: SECRET_KEY " + weakness + " — a low-entropy key lets anyone holding a sealed cookie or an encrypted TOTP secret guess it offline. Generate one with `openssl rand -hex 32`; read \"Secret Handling and Rotation\" in docs/self-hosted.md first, since a rotation ends sessions and calendar feeds, and stored fields need the old key in SECRET_KEY_PREVIOUS until they are re-encrypted."
}

// secretKeyFileModeWarning reports a key file readable or writable beyond its
// owner, and how to fix it. It never refuses the start: Docker Desktop shows
// every shared file as 0777, whatever its mode on the host.
func secretKeyFileModeWarning(keyFilePath string) string {
	mode, open := keyFileOpenToOthers(keyFilePath)
	if !open {
		return ""
	}
	return fmt.Sprintf("WARNING: other users of this machine can read or change the application key: the file SECRET_KEY_FILE names has mode %04o. Whoever reads it can decrypt the two-factor secrets in a copy of the database. The server keeps running. TO FIX IT with Docker Compose on Linux, run in the folder of the compose file: sudo chown 10001:10001 secrets/ovumcy_secret_key && sudo chmod 400 secrets/ovumcy_secret_key. Rootless Docker, userns-remap and Podman need another owner there: take it from the document named below. Without a container: chmod 600 on the file, as its owner. Swarm: `uid: \"10001\"` with `mode: 0400` on the secret. Kubernetes: `fsGroup: 10001` with `defaultMode: 0400` on the volume; the file then has mode 0440, open to the app's own group only, and this warning stays. Docker Desktop shows every shared file this way: there, keep the secrets folder private on the computer itself. If people you do not trust could open the file, rotate the key. See \"Key file permissions\" in docs/self-hosted.md.", mode)
}

// previousKeyFileModeWarning is the same report for SECRET_KEY_PREVIOUS_FILE:
// that key still opens every field not yet re-encrypted, and older backups.
func previousKeyFileModeWarning(keyFilePath string) string {
	mode, open := keyFileOpenToOthers(keyFilePath)
	if !open {
		return ""
	}
	return fmt.Sprintf("WARNING: other users of this machine can read or change the previous application key: the file %s names has mode %04o. TO FIX IT, give that file the owner and mode of the current key file (\"Key file permissions\" in docs/self-hosted.md), or run `ovumcy reencrypt-fields` and remove the file with its setting.", previousSecretKeyFileEnv, mode)
}

// keyFileOpenToOthers reports the mode of a key file that anyone but its owner
// can read or change. A Windows mode says nothing about that.
func keyFileOpenToOthers(keyFilePath string) (os.FileMode, bool) {
	if keyFilePath == "" || runtime.GOOS == "windows" {
		return 0, false
	}
	info, err := os.Stat(keyFilePath)
	if err != nil {
		return 0, false
	}
	return info.Mode().Perm(), info.Mode().Perm()&0o077 != 0
}

// logSecretKeyFileModeWarning prints those warnings, the current key's last. The
// server calls it last, so they stand at the end of the start-up log and not
// among the settings.
func logSecretKeyFileModeWarning() {
	if warning := previousKeyFileModeWarning(previousKeyFileInUse()); warning != "" {
		log.Print(warning)
	}
	if warning := secretKeyFileModeWarning(secretKeyFileInUse()); warning != "" {
		log.Print(warning)
	}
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
// the TOTP secrets and webhook URLs sealed under the old key unreadable unless
// that key moves to SECRET_KEY_PREVIOUS. The comparison is constant time, and the warning names neither key, a prefix of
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
	return "WARNING: SECRET_KEY and SECRET_KEY_FILE are both set and hold different keys. SECRET_KEY is in use and SECRET_KEY_FILE is ignored. If you remove SECRET_KEY, the instance switches to the key in SECRET_KEY_FILE: every session ends, and the TOTP secrets and webhook URLs sealed under the current key can be read only while SECRET_KEY_PREVIOUS holds it. Make both name the same key, or unset the one you do not mean to use, deliberately (see \"Secret Handling and Rotation\" in docs/self-hosted.md)."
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
