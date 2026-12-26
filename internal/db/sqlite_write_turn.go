package db

import (
	"context"
	"database/sql"
	"sync"

	"gorm.io/gorm"
)

// sqliteWriteTurn orders the write transactions this process runs on one SQLite
// database: first come, first served, and waited for before a connection or the
// database lock is taken. SQLite keeps no order of its own. A blocked writer
// polls the lock every 100 ms, so an account whose next write is ready would
// take it again and again ahead of everyone else, until their busy timeout ends
// as an error.
//
// A transaction holds the turn, so opening a second one inside it, on anything
// but the transaction's own handle, waits for itself.
type sqliteWriteTurn chan struct{}

// take waits for the turn, or for ctx. release may be called more than once.
func (turn sqliteWriteTurn) take(ctx context.Context) (release func(), err error) {
	select {
	case turn <- struct{}{}:
		return sync.OnceFunc(func() { <-turn }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// sqliteTurnPool is the gorm.ConnPool of a SQLite database. Every transaction
// gorm opens on it, its own around a single create, update or delete included,
// is a write (`_txlock=immediate`) and waits for its turn. Reads do not.
type sqliteTurnPool struct {
	*sql.DB
	turn sqliteWriteTurn
}

func (pool *sqliteTurnPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	release, err := pool.turn.take(ctx)
	if err != nil {
		return nil, err
	}
	tx, err := pool.DB.BeginTx(ctx, opts)
	if err != nil {
		release()
		return nil, err
	}
	// database/sql rolls the transaction back by itself when ctx ends.
	forget := context.AfterFunc(ctx, release)
	return &sqliteTurnTx{Tx: tx, release: func() {
		forget()
		release()
	}}, nil
}

// GetDBConn is how gorm's DB() finds the pool behind the wrapper.
func (pool *sqliteTurnPool) GetDBConn() (*sql.DB, error) { return pool.DB, nil }

type sqliteTurnTx struct {
	*sql.Tx
	release func()
}

func (tx *sqliteTurnTx) Commit() error {
	defer tx.release()
	return tx.Tx.Commit()
}

func (tx *sqliteTurnTx) Rollback() error {
	defer tx.release()
	return tx.Tx.Rollback()
}

// takeSQLiteTurns puts every write transaction of database in one queue.
func takeSQLiteTurns(database *gorm.DB, pool *sql.DB) {
	turns := &sqliteTurnPool{DB: pool, turn: make(sqliteWriteTurn, 1)}
	database.ConnPool = turns
	database.Statement.ConnPool = turns
}

// sqliteWriteTurnOf is database's queue, nil where it has none (PostgreSQL).
func sqliteWriteTurnOf(database *gorm.DB) sqliteWriteTurn {
	if pool, ok := database.ConnPool.(*sqliteTurnPool); ok {
		return pool.turn
	}
	return nil
}
