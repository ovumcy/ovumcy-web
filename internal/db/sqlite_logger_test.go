package db

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"gorm.io/gorm"
)

type databaseLoggerParamFilter interface {
	ParamsFilter(ctx context.Context, sql string, params ...interface{}) (string, []interface{})
}

// ASVS V16.2.5: Scan runs its query under gorm's own recorder, not under the
// configured logger, and a failed one must not print the values either.
func TestASVS_V16_2_5_FailedScanLogsTheQueryWithoutItsValues(t *testing.T) {
	var output bytes.Buffer
	database := openHealthProbeDB(t).Session(&gorm.Session{Logger: newDatabaseLogger(&output)})
	var name string
	if err := database.Raw("SELECT name FROM no_such_table WHERE name = ?", "private symptom").Scan(&name).Error; err == nil {
		t.Fatal("the query must fail")
	}
	if line := output.String(); !strings.Contains(line, "WHERE name = ") || strings.Contains(line, "private symptom") {
		t.Fatalf("want the query without its value, got %q", line)
	}
}

func TestNewDatabaseLoggerUsesParameterizedQueries(t *testing.T) {
	t.Parallel()

	logger := newDatabaseLogger(&bytes.Buffer{})
	filter, ok := logger.(databaseLoggerParamFilter)
	if !ok {
		t.Fatal("expected database logger to expose ParamsFilter")
	}

	sql, params := filter.ParamsFilter(context.Background(), "SELECT * FROM users WHERE email = ?", "user@example.com")
	if sql != "SELECT * FROM users WHERE email = ?" {
		t.Fatalf("expected SQL statement to be preserved, got %q", sql)
	}
	if params != nil {
		t.Fatalf("expected bind params to be suppressed, got %#v", params)
	}
}
