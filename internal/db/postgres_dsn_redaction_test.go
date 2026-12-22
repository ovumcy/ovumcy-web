package db

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// captureStdout returns what run writes to os.Stdout, where the database open
// functions point gorm's logger.
func captureStdout(t *testing.T, run func()) string {
	t.Helper()

	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	original := os.Stdout
	os.Stdout = writer
	defer func() { os.Stdout = original }()

	done := make(chan string, 1)
	go func() {
		var captured bytes.Buffer
		_, _ = io.Copy(&captured, reader)
		done <- captured.String()
	}()
	run()
	_ = writer.Close()
	return <-done
}

// ASVS V16.2.5: a DATABASE_URL the driver cannot parse is refused without the
// connection string or the driver's own text, on the returned error and on
// gorm's logger alike. The keyword shapes are ones pgx's redaction leaves
// readable.
func TestASVS_V16_2_5_UnparsableDatabaseURLNeverPrintsThePassword(t *testing.T) {
	const dummy = "dummyvalue"
	shapes := map[string]string{
		"spaces around equals": "host=db.invalid password = " + dummy + " port=abc",
		"escaped space":        `host=db.invalid password=a\ ` + dummy + " port=abc",
		"upper-case keyword":   "host=db.invalid PASSWORD=" + dummy + " port=abc",
		"plain keyword":        "host=db.invalid password=" + dummy + " port=abc",
		"url form":             "postgres://owner:" + dummy + "@db.invalid:abc/ovumcy",
	}
	for name, databaseURL := range shapes {
		t.Run(name, func(t *testing.T) {
			var openErr error
			logged := captureStdout(t, func() {
				_, openErr = openPostgresConnection(databaseURL)
			})
			if openErr == nil {
				t.Fatal("expected the unparsable DATABASE_URL to be refused")
			}
			for link := openErr; link != nil; link = errors.Unwrap(link) {
				if strings.Contains(link.Error(), dummy) {
					t.Fatalf("returned error carries the password: %q", link.Error())
				}
			}
			if strings.Contains(logged, dummy) {
				t.Fatalf("logger wrote the password: %q", logged)
			}
			if !strings.Contains(openErr.Error(), "DATABASE_URL") {
				t.Fatalf("refusal does not name DATABASE_URL: %q", openErr)
			}
		})
	}
}

// A string that parses keeps the driver's connection error, and that error
// reaches gorm's logger: the positive control for both zero assertions above.
func TestASVS_V16_2_5_ConnectionErrorsKeepTheDriverText(t *testing.T) {
	var openErr error
	logged := captureStdout(t, func() {
		_, openErr = openPostgresConnection("host=127.0.0.1 port=1 user=owner dbname=ovumcy sslmode=disable connect_timeout=2")
	})
	if openErr == nil || !strings.Contains(openErr.Error(), "failed to connect") {
		t.Fatalf("expected the driver's connection error, got %v", openErr)
	}
	if !strings.Contains(logged, "failed to initialize database") {
		t.Fatalf("captured stdout does not hold gorm's line: %q", logged)
	}
}

// ASVS V16.4.1 / V16.2.5: an error value gorm prints is redacted and cannot
// start a second line.
func TestASVS_V16_4_1_DatabaseLoggerRedactsErrorText(t *testing.T) {
	var output bytes.Buffer
	newDatabaseLogger(&output).Error(t.Context(), "failed: %v", errors.New("no row for owner@example.com\nforged line"))

	got := output.String()
	if strings.Contains(got, "owner@example.com") || strings.Contains(got, "\nforged") {
		t.Fatalf("error text printed unredacted: %q", got)
	}
	if !strings.Contains(got, `:email\x0aforged line`) {
		t.Fatalf("redacted error text missing: %q", got)
	}
}
