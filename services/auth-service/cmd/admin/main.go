// Command admin changes roles. There is no API for this on purpose: it needs
// access to the server.
//
//	admin grant-organizer|revoke-organizer <email>
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/user"
	"strings"
	"time"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/auth-service/internal/repository"
)

// timeout is for the database, not for the answer of the operator.
const timeout = 30 * time.Second

type adminConfig struct {
	config.Base
	DB postgres.Config
}

func (c adminConfig) Validate() error {
	return errors.Join(c.Base.Validate(), c.DB.Validate(c.Env))
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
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
	operator, err := operatorName()
	if err != nil {
		return err
	}

	cfg, err := config.Load[adminConfig]()
	if err != nil {
		return err
	}
	openCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	db, err := postgres.Open(openCtx, cfg.DB)
	if err != nil {
		return err
	}
	defer db.Close()
	users := repository.NewUsers(db)

	account, err := users.ByEmail(openCtx, domain.NormalizeEmail(args[1]))
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	}
	if err != nil || account.Role != from || !account.Active {
		return fmt.Errorf("no active user with this email has the role %q", from)
	}
	if err := confirm(os.Stdin, os.Stdout, account, to); err != nil {
		return err
	}

	changeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// By ID, so that it is the account that was shown.
	err = users.ChangeRole(changeCtx, account.ID, from, to, operator)
	if errors.Is(err, domain.ErrNotFound) {
		return errors.New("the account was changed in the meantime, try again")
	}
	if err != nil {
		return err
	}
	logger.New(os.Stdout, slog.LevelInfo, "auth-service", string(cfg.Env)).
		Info("role changed", "user_id", account.ID, "from", from, "to", to, "operator", operator)
	return nil
}

// confirm shows the account first: emails are not verified, so anyone could have
// registered with the address of an organizer.
func confirm(in io.Reader, out io.Writer, account domain.User, to domain.Role) error {
	// Users choose their name; %q keeps it from imitating other output.
	_, err := fmt.Fprintf(out, `User ID:    %s
Email:      %s
Name:       %q
Registered: %s
Role:       %s, will become %s

The email is not verified. Ask the person for the user_id they see in
GET /api/v1/users/me, and compare it with the one above.
Type yes to continue: `,
		account.ID, account.Email, account.FullName, account.CreatedAt.Format(time.RFC1123), account.Role, to)
	if err != nil {
		return err
	}
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if strings.TrimSpace(answer) != "yes" {
		return errors.New("cancelled, nothing was changed")
	}
	return nil
}

// operatorName asks the system, because $USER can be set to anything.
func operatorName() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", fmt.Errorf("find operator: %w", err)
	}
	return fmt.Sprintf("%s (uid %s)", u.Username, u.Uid), nil
}
