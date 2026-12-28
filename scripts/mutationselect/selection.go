package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// maxPattern keeps -run under the 128 KiB Linux allows one argument.
const maxPattern = 120_000

// selectTests narrows a mutant's `go test` to the tests behind the mutated
// code. gremlins starts it in its own copy of the package. Vet is off: it costs
// seconds per mutant, and a mutant it refuses would count as killed by a test.
func selectTests(config settings, args []string) []string {
	extra := []string{"test", "-vet=off"}
	if config.skip != "" {
		extra = append(extra, "-skip="+config.skip)
	}
	pattern, where, err := patternFor(config, ".")
	if err != nil {
		logLine(config, "whole suite: %s: %v", where, err)
	} else {
		logLine(config, "%d tests: %s", 1+strings.Count(pattern, "|"), where)
		extra = append(extra, "-run="+pattern)
	}
	return append(extra, args[1:]...)
}

// patternFor returns the -run pattern for the mutant in dir and its place.
func patternFor(config settings, dir string) (pattern, where string, err error) {
	name, position, err := findMutant(config.packageDir, dir)
	if err != nil {
		return "", "unknown place", err
	}
	where = fmt.Sprintf("%s:%d:%d", name, position.Line, position.Column)
	encoded, err := os.ReadFile(config.index)
	if err != nil {
		return "", where, err
	}
	var index Index
	if err := json.Unmarshal(encoded, &index); err != nil {
		return "", where, err
	}
	tests := index.testsAt(name, position)
	if len(tests) == 0 {
		return "", where, errors.New("no test in the index")
	}
	pattern = "^(" + strings.Join(tests, "|") + ")$"
	if len(pattern) > maxPattern {
		return "", where, fmt.Errorf("%d tests do not fit one argument", len(tests))
	}
	return pattern, where, nil
}

// findMutant names the one file in mutated that differs from original, and the
// place in the original file.
func findMutant(original, mutated string) (string, token.Position, error) {
	files, err := filepath.Glob(filepath.Join(original, "*.go"))
	if err != nil {
		return "", token.Position{}, err
	}
	for _, file := range files {
		name := filepath.Base(file)
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		before, err := os.ReadFile(file)
		if err != nil {
			return "", token.Position{}, err
		}
		after, err := os.ReadFile(filepath.Join(mutated, name))
		if err != nil {
			return "", token.Position{}, err
		}
		if bytes.Equal(before, after) {
			continue
		}
		if position, ok := firstChangedToken(before, after); ok {
			return name, position, nil
		}
	}
	return "", token.Position{}, errors.New("no file differs from the original")
}

// firstChangedToken compares tokens, not text: gremlins prints the whole file
// anew, and its printer spaces code differently from gofmt.
func firstChangedToken(before, after []byte) (token.Position, bool) {
	old, oldFile := newScanner(before)
	changed, _ := newScanner(after)
	for {
		pos, oldToken, oldText := old.Scan()
		_, newToken, newText := changed.Scan()
		// An inserted semicolon carries what stood in its place as its text.
		if oldToken != newToken || (oldToken != token.SEMICOLON && oldText != newText) {
			return oldFile.Position(pos), true
		}
		if oldToken == token.EOF {
			return token.Position{}, false
		}
	}
}

func newScanner(src []byte) (*scanner.Scanner, *token.File) {
	file := token.NewFileSet().AddFile("", -1, len(src))
	s := &scanner.Scanner{}
	s.Init(file, src, nil, 0)
	return s, file
}

// testsAt names the tests that executed any block holding the position.
func (index Index) testsAt(file string, at token.Position) []string {
	chosen := map[int]bool{}
	for _, b := range index.Files[file] {
		if b.holds(at) {
			for _, test := range b.Tests {
				chosen[test] = true
			}
		}
	}
	names := make([]string, 0, len(chosen))
	for test := range chosen {
		names = append(names, index.Tests[test])
	}
	slices.Sort(names)
	return names
}

func (b block) holds(at token.Position) bool {
	afterStart := at.Line > b.StartLine || (at.Line == b.StartLine && at.Column >= b.StartCol)
	beforeEnd := at.Line < b.EndLine || (at.Line == b.EndLine && at.Column <= b.EndCol)
	return afterStart && beforeEnd
}
