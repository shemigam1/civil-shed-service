package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"github.com/shemigami/civil-shed-service/internal/migrations"
)

const defaultTimeout = 3 * time.Second

// DB wraps the pgx connection pool. sqlc-generated queries and River both take
// the pool directly, so embed it rather than hiding it.
type DB struct {
	*pgxpool.Pool
}

// New opens a connection pool for dsn (a full postgres:// URL) and checks it
// can reach the database.
func New(ctx context.Context, dsn string) (*DB, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse DB_DSN: %w", err)
	}

	cfg.MaxConns = 25
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.MaxConnLifetime = 2 * time.Hour

	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	return &DB{Pool: pool}, nil
}

// InTx runs fn inside a transaction: committed if fn returns nil, rolled back
// if it returns an error or panics. Use the tx with a module's generated
// queries: store.New(tx).
//
//	err := db.InTx(ctx, func(tx pgx.Tx) error {
//		q := store.New(tx)
//		...
//	})
func (db *DB) InTx(ctx context.Context, fn func(tx pgx.Tx) error) (err error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	defer func() {
		if pv := recover(); pv != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			panic(pv)
		}
		if err != nil {
			if rbErr := tx.Rollback(context.WithoutCancel(ctx)); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
				err = errors.Join(err, fmt.Errorf("rollback: %w", rbErr))
			}
		}
	}()

	if err = fn(tx); err != nil {
		return err
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// Healthy pings the database with a short timeout, for health checks.
func (db *DB) Healthy(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	return db.Ping(ctx)
}

// MigrateUp applies every pending goose migration embedded from
// internal/migrations. A Postgres advisory lock makes it safe for several
// instances to call this at once (e.g. during a rolling deploy): one migrates,
// the others wait and then find nothing to do.
func (db *DB) MigrateUp(ctx context.Context) error {
	// goose works on database/sql; this borrows connections from the same pool.
	sqlDB := stdlib.OpenDBFromPool(db.Pool)
	defer sqlDB.Close()

	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return err
	}

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, migrations.FS,
		goose.WithSessionLocker(locker))
	if err != nil {
		return err
	}

	_, err = provider.Up(ctx)
	return err
}
