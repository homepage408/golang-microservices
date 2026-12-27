// Command admin changes roles. There is no API for this on purpose: it needs
// access to the server.
//
//	admin grant-organizer|revoke-organizer <email>
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/repository"
)

type adminConfig struct {
	config.Base
	DB postgres.Config
}

func (c adminConfig) Validate() error {
	return errors.Join(c.Base.Validate(), c.DB.Validate(c.Env))
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "admin:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errors.New("usage: admin grant-organizer|revoke-organizer <email>")
	}
	var from, to domain.Role
	switch args[0] {
	case "grant-organizer":
		from, to = domain.RoleUser, domain.RoleOrganizer
	case "revoke-organizer":
		from, to = domain.RoleOrganizer, domain.RoleUser
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}

	cfg, err := config.Load[adminConfig]()
	if err != nil {
		return err
	}
	db, err := postgres.Open(ctx, cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()

	id, err := repository.NewUsers(db).ChangeRole(ctx, domain.NormalizeEmail(args[1]), from, to)
	if errors.Is(err, domain.ErrNotFound) {
		return fmt.Errorf("no active user with this email has the role %q", from)
	}
	if err != nil {
		return err
	}
	logger.New(os.Stdout, slog.LevelInfo, "auth-service", string(cfg.Env)).
		Info("role changed", "user_id", id, "from", from, "to", to, "operator", os.Getenv("USER"))
	return nil
}
