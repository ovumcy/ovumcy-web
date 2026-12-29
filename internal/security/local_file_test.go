package security

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// An error that is not a path error reports no text of its own: nothing says the
// setting's value is not in it.
func TestSecretFileReadErrorKeepsOnlyThePathErrorsCause(t *testing.T) {
	const value = "value-of-the-setting"
	withCause := secretFileReadError("TEST_FILE", &fs.PathError{Op: "stat", Path: value, Err: fs.ErrPermission})
	if !errors.Is(withCause, fs.ErrPermission) {
		t.Fatalf("expected the cause to be kept, got %v", withCause)
	}
	unknown := secretFileReadError("TEST_FILE", errors.New("unexpected: "+value))
	for name, err := range map[string]error{"path error": withCause, "other error": unknown} {
		if !strings.Contains(err.Error(), "TEST_FILE could not be read") {
			t.Fatalf("%s: expected the setting to be named, got %v", name, err)
		}
		if strings.Contains(err.Error(), value) {
			t.Fatalf("%s: the error repeats the setting's value: %v", name, err)
		}
	}
}

// A file that is there and still cannot be read is refused in the same words,
// whether the open fails or the read after it.
func TestReadBoundedSecretFileDoesNotRepeatThePathOfAnUnreadableFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("file modes and /proc are read as Linux has them")
	}
	refuse := func(name, path string, cause error) {
		_, err := ReadBoundedSecretFile(path, "TEST_FILE", 1024)
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), "TEST_FILE could not be read") || strings.Contains(err.Error(), path) {
			t.Errorf("%s: got %v, want the setting and %v without the path", name, err, cause)
		}
	}
	// The process's own memory is a regular file of size 0 whose first page
	// cannot be read.
	refuse("a failing read", "/proc/self/mem", syscall.EIO)
	if os.Geteuid() == 0 {
		return // root opens a file of any mode
	}
	locked := filepath.Join(t.TempDir(), "locked.key")
	if err := os.WriteFile(locked, []byte("x"), 0o000); err != nil {
		t.Fatalf("write file: %v", err)
	}
	refuse("a failing open", locked, fs.ErrPermission)
}

// ReadBoundedRegularFile guards the operator-supplied SECRET_KEY_FILE and
// OIDC_CA_FILE reads: it must reject directories / special files and cap the
// read size. These tests pin those boundaries so a future refactor that weakens
// the size cap or the regular-file check fails loudly rather than silently. (The
// size and regular-file conditionals previously had no test exercising them and
// survived mutation.)

func TestReadBoundedRegularFile_RejectsOversizedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 64)), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := ReadBoundedRegularFile(path, "TEST_FILE", 32); err == nil {
		t.Fatal("expected a file larger than maxBytes to be rejected")
	}
}

func TestReadBoundedRegularFile_RejectsDirectory(t *testing.T) {
	if _, err := ReadBoundedRegularFile(t.TempDir(), "TEST_FILE", 1024); err == nil {
		t.Fatal("expected a directory path to be rejected as non-regular")
	}
}

func TestReadBoundedRegularFile_RejectsBlankAndDotPath(t *testing.T) {
	if _, err := ReadBoundedRegularFile("   ", "TEST_FILE", 1024); err == nil {
		t.Fatal("expected a blank path to be rejected")
	}
	if _, err := ReadBoundedRegularFile(".", "TEST_FILE", 1024); err == nil {
		t.Fatal("expected '.' to be rejected")
	}
}

func TestReadBoundedRegularFile_RejectsMissingFile(t *testing.T) {
	if _, err := ReadBoundedRegularFile(filepath.Join(t.TempDir(), "nope.key"), "TEST_FILE", 1024); err == nil {
		t.Fatal("expected a missing file to be rejected")
	}
}

// TestReadBoundedRegularFile_ReadsFileExactlyAtLimit pins the inclusive
// boundary: a file whose size equals maxBytes must read successfully. A mutant
// that flips `info.Size() > maxBytes` to `>=` would reject this file and is
// killed here.
func TestReadBoundedRegularFile_ReadsFileExactlyAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret.key")
	content := []byte(strings.Repeat("k", 32))
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	got, err := ReadBoundedRegularFile(path, "TEST_FILE", 32)
	if err != nil {
		t.Fatalf("expected a file exactly at the byte limit to read, got %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("content mismatch: got %q want %q", got, content)
	}
}

// TestReadBoundedRegularFile_ZeroMaxBytesReadsWholeFile pins the "no limit"
// contract: maxBytes <= 0 disables the size cap and returns the full file
// untruncated. This exercises all three `maxBytes > 0` guards (the os.Stat size
// pre-check, the io.LimitReader, and the post-read length check) at the
// maxBytes == 0 boundary — a mutant flipping any of them to >= 0 / <= 0 either
// rejects this non-empty file or truncates it to a single byte, and is killed.
func TestReadBoundedRegularFile_ZeroMaxBytesReadsWholeFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unbounded.key")
	content := []byte(strings.Repeat("z", 50))
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	got, err := ReadBoundedRegularFile(path, "TEST_FILE", 0)
	if err != nil {
		t.Fatalf("maxBytes=0 should disable the size cap, got %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("expected the full %d-byte content, got %d bytes (%q)", len(content), len(got), got)
	}
}
