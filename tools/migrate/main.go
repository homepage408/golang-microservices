// Command migrate applies or reverts the migrations of one service. It reads
// the same DB_* variables as the services, with the credentials of the
// migrator role.
//
//	migrate <directory> up|down|version
package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/migrator"
	"github.com/homepage408/golang-microservices/pkg/postgres"
)

type migrateConfig struct {
	config.Base
	DB postgres.Config
}

func (c migrateConfig) Validate() error {
	return errors.Join(c.Base.Validate(), c.DB.Validate(c.Env))
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "migrate:", err)
		os.Exit(1)
	}
}

func run(args []string) (err error) {
	if len(args) != 2 {
		return errors.New("usage: migrate <directory> up|down|version")
	}
	dir, command := args[0], args[1]

	cfg, err := config.Load[migrateConfig]()
	if err != nil {
		return err
	}
	m, err := migrator.Open(cfg.DB, dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, m.Close()) }()

	switch command {
	case "up":
		err = m.Up()
	case "down":
		err = m.Down()
	case "version":
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", command, err)
	}

	version, dirty, err := m.Version()
	if err != nil {
		return fmt.Errorf("read version: %w", err)
	}
	fmt.Printf("%s is at version %d", cfg.DB.Name, version)
	if dirty {
		fmt.Print(" (dirty, needs manual repair)")
	}
	fmt.Println()
	return nil
}
