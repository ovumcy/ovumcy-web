package security

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ReadBoundedRegularFile reads a file an operator named, and its error repeats
// that path. A setting that names the file of a secret goes through
// ReadBoundedSecretFile instead.
func ReadBoundedRegularFile(path string, label string, maxBytes int64) ([]byte, error) {
	return readBoundedFile(path, label, maxBytes, func(rawPath string, err error) error {
		return fmt.Errorf("%s could not be read: %s: %w", label, rawPath, err)
	})
}

// ReadBoundedSecretFile reads the file a `*_FILE` secret setting names. Its
// error gives the setting and the reason but never the setting's value, which
// may be the secret itself where a path was meant.
func ReadBoundedSecretFile(path string, label string, maxBytes int64) ([]byte, error) {
	return readBoundedFile(path, label, maxBytes, func(_ string, err error) error {
		return secretFileReadError(label, err)
	})
}

// secretFileReadError keeps only the cause inside a path error: the outer error
// repeats the path. An error of any other shape is dropped, since nothing says
// what its text holds.
func secretFileReadError(label string, err error) error {
	const hint = "the setting takes the path of a file, and its value is not repeated here"
	var pathErr *fs.PathError
	if !errors.As(err, &pathErr) {
		return fmt.Errorf("%s could not be read (%s)", label, hint)
	}
	return fmt.Errorf("%s could not be read: %w (%s)", label, pathErr.Err, hint)
}

func readBoundedFile(path string, label string, maxBytes int64, readError func(rawPath string, err error) error) ([]byte, error) {
	rawPath := strings.TrimSpace(path)
	cleanPath := filepath.Clean(rawPath)
	if rawPath == "" || cleanPath == "." {
		return nil, fmt.Errorf("%s must reference a regular file", label)
	}

	info, err := os.Stat(cleanPath)
	if err != nil {
		return nil, readError(rawPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must reference a regular file", label)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("%s must be at most %d bytes", label, maxBytes)
	}

	// #nosec G304 -- caller-supplied path is operator-managed local startup/runtime configuration and validated as a regular file before read.
	file, err := os.Open(cleanPath)
	if err != nil {
		return nil, readError(rawPath, err)
	}
	defer func() { _ = file.Close() }()

	reader := io.Reader(file)
	if maxBytes > 0 {
		reader = io.LimitReader(file, maxBytes+1)
	}
	content, err := io.ReadAll(reader)
	if err != nil {
		return nil, readError(rawPath, err)
	}
	if maxBytes > 0 && int64(len(content)) > maxBytes {
		return nil, fmt.Errorf("%s must be at most %d bytes", label, maxBytes)
	}
	return content, nil
}
