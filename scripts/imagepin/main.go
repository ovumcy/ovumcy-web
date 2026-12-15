// Command imagepin rewrites every shipped reference to a released runtime
// image — each compose file's ${OVUMCY_IMAGE:-...} fallback, each example
// .env pin and each README image reference — to
// ghcr.io/ovumcy/ovumcy-web:<version>@<digest>, so a deployment file names
// the exact bytes a release published instead of a tag the registry can move.
//
// It runs after the release tag's Docker Image workflow has published and
// signed the image: the digest does not exist before that. Without -digest it
// resolves the tag's index digest from GHCR anonymously.
//
//	go run ./scripts/imagepin -version v2.6.0 [-digest sha256:<64 hex>]
//
// scripts/readmeversion then holds every pin to one tag and one digest.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	imageName       = "ghcr.io/ovumcy/ovumcy-web"
	registryBaseURL = "https://ghcr.io"
	repositoryPath  = "ovumcy/ovumcy-web"
)

var (
	versionPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	digestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// A release-tag reference, pinned or not. `:main`, `:latest` and a
	// `:$TAG` placeholder are left alone: they are not release pins. The
	// leading group (kept by the replacement) and the trailing \b keep
	// `evilghcr.io/...` and `...:v2.5.0x` out.
	imageRefPattern = regexp.MustCompile(`(^|[^A-Za-z0-9_])ghcr\.io/ovumcy/ovumcy-web:v\d+\.\d+\.\d+(?:@sha256:[0-9a-f]{64})?\b`)
)

func main() {
	version := flag.String("version", "", "release tag to pin, e.g. v2.6.0")
	digest := flag.String("digest", "", "index digest (sha256:...); resolved from GHCR when empty")
	root := flag.String("root", ".", "repository root")
	flag.Parse()

	client := &http.Client{Timeout: 30 * time.Second}
	if err := run(*root, *version, *digest, ghcrResolver(client, registryBaseURL), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "imagepin:", err)
		os.Exit(1)
	}
}

func run(root, version, digest string, resolve func(string) (string, error), out io.Writer) error {
	if !versionPattern.MatchString(version) {
		return fmt.Errorf("-version %q is not a release tag (vX.Y.Z)", version)
	}
	if digest == "" {
		resolved, err := resolve(version)
		if err != nil {
			return fmt.Errorf("resolve %s:%s: %w", imageName, version, err)
		}
		digest = resolved
	}
	if !digestPattern.MatchString(digest) {
		return fmt.Errorf("digest %q is not sha256:<64 lowercase hex>", digest)
	}
	ref := imageName + ":" + version + "@" + digest

	files, err := pinSites(root)
	if err != nil {
		return err
	}
	total := 0
	for _, path := range files {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		count := len(imageRefPattern.FindAllIndex(content, -1))
		if count == 0 {
			continue
		}
		total += count
		updated := imageRefPattern.ReplaceAll(content, []byte("${1}"+ref))
		if string(updated) == string(content) {
			continue
		}
		if err := os.WriteFile(path, updated, 0o644); err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if _, err := fmt.Fprintf(out, "pinned %s (%d)\n", filepath.ToSlash(rel), count); err != nil {
			return err
		}
	}
	if total == 0 {
		return errors.New("no release image reference found: nothing was pinned")
	}
	_, err = fmt.Fprintf(out, "every image reference now names %s\n", ref)
	return err
}

// pinSites lists the files an operator deploys from: README.md, every compose
// file and every .env.example, walking the tree but not into dot-directories,
// node_modules or a nested checkout (a directory with its own go.mod or .git).
func pinSites(root string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && isOutsideTree(path, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if (path == filepath.Join(root, "README.md")) || name == ".env.example" || isComposeFile(name) {
			files = append(files, path)
		}
		return nil
	})
	return files, err
}

func isOutsideTree(path, name string) bool {
	if strings.HasPrefix(name, ".") || name == "node_modules" {
		return true
	}
	for _, marker := range []string{"go.mod", ".git"} {
		if _, err := os.Stat(filepath.Join(path, marker)); err == nil {
			return true
		}
	}
	return false
}

func isComposeFile(name string) bool {
	if name == "compose.yml" || name == "compose.yaml" {
		return true
	}
	return strings.HasPrefix(name, "docker-compose") && (strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml"))
}

// ghcrResolver answers the index digest a release tag names, through the
// registry's anonymous pull token, reading Docker-Content-Digest off a HEAD.
func ghcrResolver(client *http.Client, base string) func(string) (string, error) {
	return func(version string) (string, error) {
		tokenResponse, err := client.Get(base + "/token?scope=repository:" + repositoryPath + ":pull")
		if err != nil {
			return "", err
		}
		defer func() { _ = tokenResponse.Body.Close() }()
		if tokenResponse.StatusCode != http.StatusOK {
			return "", fmt.Errorf("token endpoint answered %s", tokenResponse.Status)
		}
		var token struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(io.LimitReader(tokenResponse.Body, 1<<16)).Decode(&token); err != nil || token.Token == "" {
			return "", fmt.Errorf("token endpoint returned no token: %v", err)
		}

		request, err := http.NewRequest(http.MethodHead, base+"/v2/"+repositoryPath+"/manifests/"+version, nil)
		if err != nil {
			return "", err
		}
		request.Header.Set("Authorization", "Bearer "+token.Token)
		request.Header.Set("Accept", "application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json")
		manifest, err := client.Do(request)
		if err != nil {
			return "", err
		}
		_ = manifest.Body.Close()
		if manifest.StatusCode != http.StatusOK {
			return "", fmt.Errorf("manifest %s answered %s", version, manifest.Status)
		}
		digest := manifest.Header.Get("Docker-Content-Digest")
		if !digestPattern.MatchString(digest) {
			return "", fmt.Errorf("manifest %s carries no usable digest (%q)", version, digest)
		}
		return digest, nil
	}
}
