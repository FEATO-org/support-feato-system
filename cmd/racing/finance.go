package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func runFinance(ctx context.Context, args []string, getenv func(string) string, out, diagnostic io.Writer) error {
	const usage = "usage: racing finance open|show|close|start|result|cancel-race|settle|daily|weekly|audit|join|leave|buy|change|cancel-ticket|correct [flags]"
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(out, usage)
		return nil
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	race := flags.String("race", "", "race ID (JST Monday YYYY-MM-DD/01 through /14)")
	date := flags.String("date", "", "JST date or Monday week key (YYYY-MM-DD)")
	user := flags.String("user", "", "authorized account's Discord user ID")
	request := flags.String("request", "", "operation's unique Discord interaction ID")
	consent := flags.String("consent", "", "explicitly accepted FGB consent version")
	reason := flags.String("reason", "", "private administrative reason")
	actor := flags.String("actor", "", "authorized administrator's Discord ID (correction)")
	available := flags.Int64("available-delta", 0, "audited correction to available funds")
	debt := flags.Int64("debt-delta", 0, "audited correction to debt")
	horse := flags.Int("horse", 0, "horse ID for exercising the wager contract")
	stake := flags.Int64("stake", 0, "stake in whole F$")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New(usage)
	}
	dsn := getenv("RACING_DB_DSN")
	if dsn == "" {
		return errors.New("set RACING_DB_DSN for the authorized database")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return errors.New("invalid RACING_DB_DSN")
	}
	defer db.Close()
	service := usecase.NewRacingFinance(infrastructure.NewRacingFinanceRepository(db))
	var result any
	input := usecase.FinanceBet{User: *user, RaceID: *race, Interaction: *request, HorseID: *horse, Stake: *stake}
	switch args[0] {
	case "open":
		result, err = service.Open(ctx, *race)
	case "show":
		result, err = service.Race(ctx, *race)
	case "close":
		result, err = service.Close(ctx, *race)
	case "start":
		result, err = service.Start(ctx, *race)
	case "result":
		result, err = service.ConfirmResult(ctx, *race)
	case "cancel-race":
		result, err = service.CancelRace(ctx, *race, *reason)
	case "settle":
		result, err = service.SettleRace(ctx, *race)
	case "daily":
		err = service.DailyLoans(ctx, *date)
	case "weekly":
		err = service.WeeklySettlement(ctx, *date)
	case "audit":
		result, err = service.Audit(ctx)
	case "join":
		err = service.Join(ctx, *user, *request, *consent)
	case "leave":
		err = service.Leave(ctx, *user, *request)
	case "buy":
		_, err = service.Purchase(ctx, input)
	case "change":
		_, err = service.Change(ctx, input)
	case "cancel-ticket":
		_, err = service.CancelTicket(ctx, *race, *user, *request)
	case "correct":
		err = service.Correct(ctx, usecase.FinanceCorrection{
			User: *user, Request: *request, Actor: *actor, Reason: *reason, Available: *available, Debt: *debt,
		})
	default:
		return errors.New(usage)
	}
	if err != nil {
		for _, known := range []error{usecase.ErrFinanceMissing, usecase.ErrFinanceConflict, usecase.ErrFinanceState,
			usecase.ErrBettingClosed, usecase.ErrInvalidBet, usecase.ErrParticipation, usecase.ErrInsufficientFunds,
			usecase.ErrFinanceInvariant, context.Canceled, context.DeadlineExceeded} {
			if errors.Is(err, known) {
				return known
			}
		}
		return errors.New("racing finance operation failed")
	}
	if result == nil {
		fmt.Fprintln(out, "ok")
		return nil
	}
	if err := writeJSON(out, result); err != nil {
		return err
	}
	if audit, ok := result.(usecase.FinanceAudit); ok &&
		(audit.BalanceMismatches != 0 || audit.HeldMismatches != 0 || audit.SettlementMismatches != 0) {
		return usecase.ErrFinanceInvariant
	}
	return nil
}
