package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Built at run time and low in entropy, so the secret scanner reads no key here.
var (
	conflictEnvKey  = strings.Repeat("conflict-env-key-", 3)
	conflictFileKey = strings.Repeat("conflict-file-key-", 3)
)

// Not parallel: it sets process environment and captures the process-wide log
// output.
func TestResolveSecretKeyWarnsWhenTheKeySourcesDisagree(t *testing.T) {
	cases := []struct {
		name     string
		envKey   string
		fileBody string // "" means no SECRET_KEY_FILE; "missing" a path that does not exist
		warns    bool
		wantKey  string
	}{
		{name: "differ", envKey: conflictEnvKey, fileBody: conflictFileKey + "\n", warns: true, wantKey: conflictEnvKey},
		{name: "equal", envKey: conflictEnvKey, fileBody: conflictEnvKey + "\n", wantKey: conflictEnvKey},
		{name: "only the environment", envKey: conflictEnvKey, wantKey: conflictEnvKey},
		{name: "only the file", fileBody: conflictFileKey + "\n", wantKey: conflictFileKey},
		{name: "unreadable file beside the environment", envKey: conflictEnvKey, fileBody: "missing", wantKey: conflictEnvKey},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			filePath := ""
			switch tc.fileBody {
			case "":
			case "missing":
				filePath = filepath.Join(t.TempDir(), "absent")
			default:
				filePath = filepath.Join(t.TempDir(), "secret_key")
				if err := os.WriteFile(filePath, []byte(tc.fileBody), 0o600); err != nil {
					t.Fatalf("write key file: %v", err)
				}
			}
			t.Setenv("SECRET_KEY", tc.envKey)
			t.Setenv("SECRET_KEY_FILE", filePath)

			var output bytes.Buffer
			original := log.Writer()
			log.SetOutput(&output)
			t.Cleanup(func() { log.SetOutput(original) })

			got, err := resolveSecretKey()
			if err != nil {
				t.Fatalf("resolveSecretKey: %v", err)
			}
			if got != tc.wantKey {
				t.Fatalf("the key in use changed: precedence must stay SECRET_KEY first")
			}
			logged := output.String()
			if warned := strings.Contains(logged, "hold different keys"); warned != tc.warns {
				t.Fatalf("conflict warning present=%t, want %t; log:\n%s", warned, tc.warns, logged)
			}
			if tc.warns && !strings.Contains(logged, "SECRET_KEY is in use") {
				t.Fatalf("the warning must say which key is in use; log:\n%s", logged)
			}
			for _, key := range []string{conflictEnvKey, conflictFileKey} {
				for _, fragment := range []string{key, key[:8], key[len(key)-8:]} {
					if strings.Contains(logged, fragment) {
						t.Fatalf("the log must carry no key, prefix or suffix of one; found %q", fragment)
					}
				}
			}
		})
	}
}
