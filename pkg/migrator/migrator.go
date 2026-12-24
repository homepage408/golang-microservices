// Package migrator applies the SQL migrations of a service.
package migrator

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/golang-migrate/migrate/v4"
	pgxmigrate "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	_ "github.com/golang-migrate/migrate/v4/source/file" // reads migrations from disk
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/homepage408/golang-microservices/pkg/postgres"
)

// versionTable lives in its own schema, created by deploy/postgres/init.sh, so
// that the app role cannot change it.
const versionTable = `"migrations"."schema_migrations"`

// Migrator runs the migrations found in one directory.
type Migrator struct {
	m *migrate.Migrate
}

// Open connects with the migrator role. The caller must close the Migrator.
func Open(cfg postgres.Config, dir string) (*Migrator, error) {
	path, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve migrations directory: %w", err)
	}
	poolConfig, err := cfg.PoolConfig()
	if err != nil {
		return nil, err
	}
	conn := poolConfig.ConnConfig
	// Give up instead of queueing behind a long transaction, which would block
	// every later query on the same table.
	conn.RuntimeParams["lock_timeout"] = "5s"

	db := stdlib.OpenDB(*conn)
	driver, err := pgxmigrate.WithInstance(db, &pgxmigrate.Config{
		MigrationsTable:       versionTable,
		MigrationsTableQuoted: true,
	})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("connect to %s: %w", cfg.Name, err), db.Close())
	}
	m, err := migrate.NewWithDatabaseInstance("file://"+path, cfg.Name, driver)
	if err != nil {
		return nil, errors.Join(fmt.Errorf("open migrations: %w", err), driver.Close())
	}
	return &Migrator{m: m}, nil
}

// Up applies all pending migrations.
func (m *Migrator) Up() error { return ignoreNoChange(m.m.Up()) }

// Down reverts only the latest migration.
func (m *Migrator) Down() error { return ignoreNoChange(m.m.Steps(-1)) }

// Version returns the current version, or 0 when nothing is applied. A dirty
// database needs manual repair, because its last migration failed halfway.
func (m *Migrator) Version() (version uint, dirty bool, err error) {
	version, dirty, err = m.m.Version()
	if errors.Is(err, migrate.ErrNilVersion) {
		return 0, false, nil
	}
	return version, dirty, err
}

// Close releases the database connection.
func (m *Migrator) Close() error {
	sourceErr, dbErr := m.m.Close()
	return errors.Join(sourceErr, dbErr)
}

func ignoreNoChange(err error) error {
	if errors.Is(err, migrate.ErrNoChange) {
		return nil
	}
	return err
}
