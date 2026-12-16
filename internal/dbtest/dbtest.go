// Package dbtest gives integration tests a real, migrated Postgres database.
//
// One container is started per test binary (so per package), the migrations
// are applied once to a template database, and every New call clones that
// template into a fresh database, which takes milliseconds. Tests therefore
// get full isolation, can run in parallel and can commit freely.
//
// Tests are skipped when Docker isn't available. The container is removed by
// testcontainers' reaper when the test binary exits.
package dbtest

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/shemigami/civil-shed-service/internal/database"
	"github.com/shemigami/civil-shed-service/internal/ids"
)

// PostgresImage should match the version in docker-compose.yml.
const PostgresImage = "postgres:18-alpine"

const templateDB = "civilshed_template"

var (
	setupOnce sync.Once
	setupErr  error
	baseDSN   *url.URL      // points at the template database
	admin     *pgxpool.Pool // connected to the "postgres" maintenance database

	// Cloning the same template concurrently can fail with "source database
	// is being accessed by other users", so clones are serialised.
	createMu sync.Mutex
)

// New returns a connection to a fresh database with all migrations applied.
// It is dropped when the test ends.
func New(t *testing.T) *database.DB {
	t.Helper()
	return create(t, templateDB)
}

// NewEmpty returns a connection to a fresh database with no migrations
// applied, for testing the migrations themselves.
func NewEmpty(t *testing.T) *database.DB {
	t.Helper()
	return create(t, "template1")
}

func create(t *testing.T, template string) *database.DB {
	t.Helper()
	testcontainers.SkipIfProviderIsNotHealthy(t)

	setupOnce.Do(func() { setupErr = setup() })
	if setupErr != nil {
		t.Fatalf("dbtest setup: %v", setupErr)
	}

	ctx := context.Background()
	name := "t_" + strings.ReplaceAll(ids.New().String(), "-", "")

	createMu.Lock()
	_, err := admin.Exec(ctx, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, template))
	createMu.Unlock()
	if err != nil {
		t.Fatalf("create test database: %v", err)
	}

	db, err := database.New(ctx, dsnFor(name))
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}

	t.Cleanup(func() {
		db.Close()
		_, _ = admin.Exec(context.Background(), fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})

	return db
}

func setup() error {
	ctx := context.Background()

	ctr, err := postgres.Run(ctx, PostgresImage,
		postgres.WithDatabase(templateDB),
		postgres.WithUsername("civilshed"),
		postgres.WithPassword("civilshed"),
		postgres.BasicWaitStrategies(),
	)
	if err != nil {
		return fmt.Errorf("start postgres container: %w", err)
	}

	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return err
	}
	baseDSN, err = url.Parse(dsn)
	if err != nil {
		return err
	}

	// Migrate the template, then disconnect: a database can only be cloned
	// while nothing is connected to it.
	tmpl, err := database.New(ctx, dsn)
	if err != nil {
		return err
	}
	err = tmpl.MigrateUp(ctx)
	tmpl.Close()
	if err != nil {
		return fmt.Errorf("migrate template: %w", err)
	}

	admin, err = pgxpool.New(ctx, dsnFor("postgres"))
	if err != nil {
		return err
	}
	return nil
}

func dsnFor(database string) string {
	u := *baseDSN
	u.Path = "/" + database
	return u.String()
}
