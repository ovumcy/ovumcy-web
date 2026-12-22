package db

import (
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// errPostgresURLUnparsable replaces the driver's parse error. pgx redacts the
// password in that error on a best-effort basis only (a keyword-form string
// with spaces around "=" or an escaped space keeps it), and its inner text can
// quote part of a malformed value, so neither is kept or wrapped.
var errPostgresURLUnparsable = errors.New("open postgres: DATABASE_URL could not be parsed as a PostgreSQL connection string (check its syntax, its options and any certificate or service file it or a PG* environment variable names)")

func openPostgresConnection(databaseURL string) (*gorm.DB, error) {
	// Parsed before gorm.Open: gorm writes a failed initialization to its own
	// logger before returning the error.
	if _, err := pgx.ParseConfig(databaseURL); err != nil {
		return nil, errPostgresURLUnparsable
	}

	database, err := gorm.Open(postgres.Open(databaseURL), newGORMConfig(os.Stdout))
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}

	// Cap the connection pool. Without limits pgx/lib/pq will open a new
	// connection for every goroutine, exhausting Postgres's max_connections
	// under load. 10 open / 5 idle is a conservative bound suitable for a
	// single-operator deployment; adjust via DATABASE_POOL_* env vars if
	// this is ever extracted to config.
	// codecov:ignore:start -- no Postgres instance in unit-test coverage; the pool config runs only on the optional Postgres deployment path (exercised by the postgres e2e smoke)
	sqlDB, err := database.DB()
	if err != nil {
		return nil, fmt.Errorf("get postgres sql.DB: %w", err)
	}
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetMaxIdleConns(5)
	sqlDB.SetConnMaxLifetime(time.Hour)
	// codecov:ignore:end

	return database, nil
}
