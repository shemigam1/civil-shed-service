package database_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/shemigami/civil-shed-service/internal/dbtest"
)

func TestMigrateUpConcurrently(t *testing.T) {
	db := dbtest.NewEmpty(t)
	ctx := context.Background()

	// Several instances starting at once (a rolling deploy) must not race:
	// the advisory lock lets one migrate while the others wait.
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i := range errs {
		wg.Go(func() { errs[i] = db.MigrateUp(ctx) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("migrate %d: %v", i, err)
		}
	}

	// Running again must be a no-op: the binary migrates on every start.
	if err := db.MigrateUp(ctx); err != nil {
		t.Fatalf("second migrate up: %v", err)
	}

	var version int64
	err := db.QueryRow(ctx, `SELECT max(version_id) FROM goose_db_version`).Scan(&version)
	if err != nil {
		t.Fatalf("read goose version: %v", err)
	}
	if version < 1 {
		t.Fatalf("expected at least migration 1 applied, got version %d", version)
	}
}

func TestHealthy(t *testing.T) {
	db := dbtest.New(t)
	if err := db.Healthy(context.Background()); err != nil {
		t.Fatalf("healthy: %v", err)
	}
}

func TestInTx(t *testing.T) {
	db := dbtest.New(t)
	ctx := context.Background()

	if _, err := db.Exec(ctx, `CREATE TABLE things (name text PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	insert := func(name string) func(pgx.Tx) error {
		return func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO things (name) VALUES ($1)`, name)
			return err
		}
	}
	exists := func(name string) bool {
		var ok bool
		if err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM things WHERE name = $1)`, name).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	t.Run("commits on success", func(t *testing.T) {
		if err := db.InTx(ctx, insert("kept")); err != nil {
			t.Fatal(err)
		}
		if !exists("kept") {
			t.Fatal("row should be committed")
		}
	})

	t.Run("rolls back on error", func(t *testing.T) {
		boom := errors.New("boom")
		err := db.InTx(ctx, func(tx pgx.Tx) error {
			if err := insert("dropped")(tx); err != nil {
				return err
			}
			return boom
		})
		if !errors.Is(err, boom) {
			t.Fatalf("want boom, got %v", err)
		}
		if exists("dropped") {
			t.Fatal("row should be rolled back")
		}
	})

	t.Run("rolls back and re-panics on panic", func(t *testing.T) {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatal("panic should propagate")
				}
			}()
			_ = db.InTx(ctx, func(tx pgx.Tx) error {
				_ = insert("panicked")(tx)
				panic("boom")
			})
		}()
		if exists("panicked") {
			t.Fatal("row should be rolled back")
		}
	})
}

func TestDatabasesAreIsolated(t *testing.T) {
	a, b := dbtest.New(t), dbtest.New(t)
	ctx := context.Background()

	if _, err := a.Exec(ctx, `CREATE TABLE only_in_a (id int)`); err != nil {
		t.Fatal(err)
	}
	var found bool
	err := b.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_tables WHERE tablename = 'only_in_a')`).Scan(&found)
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Fatal("databases from dbtest.New should not share tables")
	}
}
