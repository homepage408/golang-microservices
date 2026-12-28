// Command admin decides about refunds that need a person. There is no API for
// this on purpose: it needs access to the server.
//
//	admin retry-refund|refund-review <payment ID> <operator> <reason>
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
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/homepage408/golang-microservices/pkg/config"
	"github.com/homepage408/golang-microservices/pkg/logger"
	"github.com/homepage408/golang-microservices/pkg/postgres"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/domain"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/repository"
	"github.com/homepage408/golang-microservices/services/payment-service/internal/usecase"
)

// timeout is for the database, not for the answer of the operator.
const timeout = 30 * time.Second

const usage = "usage: admin retry-refund|refund-review <payment ID> <operator> <reason>"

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
	if len(args) != 4 {
		return errors.New(usage)
	}
	id, err := uuid.Parse(args[1])
	if err != nil {
		return errors.New("the payment ID is not a UUID")
	}
	by, err := operator(args[2], args[3])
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
	var payments usecase.AdminRepository = repository.NewPayments(db)

	p, err := payments.ByID(openCtx, id.String())
	if errors.Is(err, domain.ErrNotFound) {
		return errors.New("there is no payment with this ID")
	}
	if err != nil {
		return err
	}
	var change func(context.Context, string, usecase.Operator) error
	switch args[0] {
	case "retry-refund":
		if !p.RefundStopped {
			return fmt.Errorf("the refund of this payment did not stop, its status is %q", p.Status)
		}
		change = payments.RetryRefund
	case "refund-review":
		if p.Status != domain.ReviewRequired {
			return fmt.Errorf("this payment is not in review, its status is %q", p.Status)
		}
		change = payments.RefundReviewed
	default:
		return errors.New(usage)
	}
	if err := confirm(os.Stdin, os.Stdout, p); err != nil {
		return err
	}

	changeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	err = change(changeCtx, p.ID, by)
	if errors.Is(err, domain.ErrConflict) {
		return errors.New("the payment was changed in the meantime, try again")
	}
	if err != nil {
		return err
	}
	logger.New(os.Stdout, slog.LevelInfo, "payment-service", string(cfg.Env)).
		Info("refund started by operator", "payment_id", p.ID, "operator", by.Name, "reason", by.Reason)
	return nil
}

func confirm(in io.Reader, out io.Writer, p domain.Payment) error {
	_, err := fmt.Fprintf(out, `Payment:  %s
Booking:  %s
Status:   %s
Expected: %d %s
Received: %d %s

The received amount will be sent back to the user.
Type yes to continue: `, p.ID, p.BookingID, p.Status, p.Amount, p.Currency, p.Received.Amount, p.Received.Currency)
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

// operator adds the system user to the given name, because the name can be
// anything.
func operator(name, reason string) (usecase.Operator, error) {
	name, reason = strings.TrimSpace(name), strings.TrimSpace(reason)
	for _, text := range []string{name, reason} {
		if text == "" || len(text) > 200 || !utf8.ValidString(text) || strings.ContainsFunc(text, unicode.IsControl) {
			return usecase.Operator{}, errors.New("operator and reason need 1 to 200 characters without control characters")
		}
	}
	u, err := user.Current()
	if err != nil {
		return usecase.Operator{}, fmt.Errorf("find system user: %w", err)
	}
	return usecase.Operator{Name: fmt.Sprintf("%s (%s, uid %s)", name, u.Username, u.Uid), Reason: reason}, nil
}
