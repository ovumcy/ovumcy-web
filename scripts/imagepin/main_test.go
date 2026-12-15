package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testDigest = "sha256:4f4440fe57f9671eb37bd84bbe5d51648a874406c15b50cd51577ea9af865a31"

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, rel string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func noResolve(string) (string, error) { return "", errors.New("resolver must not run") }

func TestRunPinsEveryDeploymentSiteAndLeavesTheRestAlone(t *testing.T) {
	root := t.TempDir()
	old := "ghcr.io/ovumcy/ovumcy-web:v2.4.0"
	oldPinned := old + "@sha256:" + strings.Repeat("a", 64)
	writeFile(t, root, "docker-compose.yml", "image: ${OVUMCY_IMAGE:-"+old+"}\n")
	writeFile(t, root, "docs/examples/postgres/docker-compose.yml", "image: ${OVUMCY_IMAGE:-"+oldPinned+"}\n")
	writeFile(t, root, "docs/examples/x/.env.example", "OVUMCY_IMAGE="+old+"\n")
	writeFile(t, root, "README.md", "run "+old+" or :main or ghcr.io/ovumcy/ovumcy-web:$TAG\n")
	writeFile(t, root, "docs/self-hosted.md", "historic "+old+"\n")
	writeFile(t, root, "nested/go.mod", "module nested\n")
	writeFile(t, root, "nested/docker-compose.yml", "image: ${OVUMCY_IMAGE:-"+old+"}\n")

	var out bytes.Buffer
	if err := run(root, "v2.5.0", testDigest, noResolve, &out); err != nil {
		t.Fatalf("run: %v", err)
	}
	want := "ghcr.io/ovumcy/ovumcy-web:v2.5.0@" + testDigest
	for _, rel := range []string{"docker-compose.yml", "docs/examples/postgres/docker-compose.yml", "docs/examples/x/.env.example"} {
		if got := readFile(t, root, rel); !strings.Contains(got, want) || strings.Contains(got, "v2.4.0") {
			t.Errorf("%s not pinned: %q", rel, got)
		}
	}
	if got := readFile(t, root, "README.md"); got != "run "+want+" or :main or ghcr.io/ovumcy/ovumcy-web:$TAG\n" {
		t.Errorf("README rewritten wrongly: %q", got)
	}
	if got := readFile(t, root, "docs/self-hosted.md"); !strings.Contains(got, old) {
		t.Errorf("a file outside the deployment sites was rewritten: %q", got)
	}
	if got := readFile(t, root, "nested/docker-compose.yml"); !strings.Contains(got, old) {
		t.Errorf("a nested checkout was rewritten: %q", got)
	}
}

func TestRunRefusesBadInputAndAnEmptyTree(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "README.md", "no image here\n")
	for _, tc := range []struct{ version, digest, want string }{
		{"2.5.0", testDigest, "not a release tag"},
		{"v2.5.0", "sha256:ABC", "not sha256"},
		{"v2.5.0", testDigest, "nothing was pinned"},
	} {
		err := run(root, tc.version, tc.digest, noResolve, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("run(%q, %q) = %v, want %q", tc.version, tc.digest, err, tc.want)
		}
	}
	failing := func(string) (string, error) { return "", errors.New("offline") }
	if err := run(root, "v2.5.0", "", failing, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("a resolver failure must stop the run, got %v", err)
	}
}

func TestGHCRResolverReadsTheIndexDigest(t *testing.T) {
	var sawAuth, sawAccept string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token" && r.URL.Query().Get("scope") == "repository:ovumcy/ovumcy-web:pull":
			_, _ = w.Write([]byte(`{"token":"anon"}`))
		case r.Method == http.MethodHead && r.URL.Path == "/v2/ovumcy/ovumcy-web/manifests/v2.5.0":
			sawAuth, sawAccept = r.Header.Get("Authorization"), r.Header.Get("Accept")
			w.Header().Set("Docker-Content-Digest", testDigest)
		case r.URL.Path == "/v2/ovumcy/ovumcy-web/manifests/v9.9.9":
			w.Header().Set("Docker-Content-Digest", "md5:x")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	resolve := ghcrResolver(server.Client(), server.URL)

	digest, err := resolve("v2.5.0")
	if err != nil || digest != testDigest {
		t.Fatalf("resolve = %q, %v", digest, err)
	}
	if sawAuth != "Bearer anon" || !strings.Contains(sawAccept, "image.index") {
		t.Errorf("manifest request: auth=%q accept=%q", sawAuth, sawAccept)
	}
	if _, err := resolve("v9.9.9"); err == nil {
		t.Errorf("a non-sha256 digest must be refused")
	}
	if _, err := resolve("v0.0.1"); err == nil {
		t.Errorf("a missing tag must be refused")
	}
	if _, err := ghcrResolver(server.Client(), server.URL+"/nope")("v2.5.0"); err == nil {
		t.Errorf("a failed token request must be refused")
	}
}
