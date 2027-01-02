package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

var errUsage = errors.New("pass exactly one of -write, -write-texts or -check")

type runMode string

const (
	modeWrite      runMode = "write"
	modeWriteTexts runMode = "write-texts"
	modeCheck      runMode = "check"
)

func modeFromFlags(args []string) (runMode, error) {
	flags := flag.NewFlagSet("licensesdoc", flag.ContinueOnError)
	asked := map[runMode]*bool{
		modeWrite:      flags.Bool(string(modeWrite), false, "rewrite the generated block in "+inventoryPath+", and "+textsPath),
		modeWriteTexts: flags.Bool(string(modeWriteTexts), false, "rewrite "+textsPath+" from the committed inventory"),
		modeCheck:      flags.Bool(string(modeCheck), false, "verify both files against the report on stdin"),
	}
	err := flags.Parse(args)
	var chosen []runMode
	for mode, set := range asked {
		if *set {
			chosen = append(chosen, mode)
		}
	}
	if err != nil || len(chosen) != 1 {
		return "", errUsage
	}
	return chosen[0], nil
}

// run carries out the command over the two documents in directory and returns
// what it did. The go.mod and the build graph are always the working
// directory's.
func run(args []string, report io.Reader, directory string) (string, error) {
	mode, err := modeFromFlags(args)
	if err != nil {
		return "", err
	}

	goMod, err := os.ReadFile("go.mod")
	if err != nil {
		return "", err
	}
	if err := verifyOverridePins(string(goMod)); err != nil {
		return "", err
	}
	table := ""
	if mode != modeWriteTexts {
		if table, err = tableFromReport(bufio.NewScanner(report)); err != nil {
			return "", err
		}
	}

	inventory, textsFile := filepath.Join(directory, inventoryPath), filepath.Join(directory, textsPath)
	document, err := os.ReadFile(inventory)
	if err != nil {
		return "", err
	}
	updated, committed, err := replaceBlock(string(document), table)
	if err != nil {
		return "", err
	}
	if mode == modeWriteTexts {
		updated, table = string(document), committed
	}
	if mode == modeCheck && table != committed {
		return "", fmt.Errorf("%s is stale — regenerate it (the go-licenses version is GO_LICENSES_VERSION in .github/workflows/ci.yml; the env pins the shipped binary's graph):\n\n    go install github.com/google/go-licenses@<GO_LICENSES_VERSION>\n    GOOS=linux CGO_ENABLED=0 go-licenses report ./cmd/ovumcy | go run ./scripts/licensesdoc -write\n\n%s", inventoryPath, diffSummary(committed, table))
	}

	texts, err := textsForTable(table)
	if err != nil {
		return "", err
	}
	if mode == modeCheck {
		if err := verifyShippedTexts(textsFile, texts); err != nil {
			return "", err
		}
		return "the inventory and the license texts match the dependency report", nil
	}
	return "wrote " + inventoryPath + " and " + textsPath, errors.Join(
		os.WriteFile(inventory, []byte(updated), 0o644),
		os.WriteFile(textsFile, []byte(texts), 0o644),
	)
}

// verifyShippedTexts ignores the line endings a Windows checkout adds.
func verifyShippedTexts(textsFile string, want string) error {
	shipped, err := os.ReadFile(textsFile)
	if err != nil || strings.ReplaceAll(string(shipped), "\r\n", "\n") != want {
		return errors.Join(fmt.Errorf("%s does not hold the license files of the pinned modules; regenerate it: go run ./scripts/licensesdoc -write-texts", textsPath), err)
	}
	return nil
}
