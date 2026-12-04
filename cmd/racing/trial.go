package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"io"

	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/usecase"
)

func runTrialReport(ctx context.Context, flags *flag.FlagSet, args []string, getenv func(string) string, out io.Writer) error {
	week := flags.String("week", "", "JST Monday YYYY-MM-DD, or last")
	from := flags.String("from", "", "inclusive JST date YYYY-MM-DD")
	until := flags.String("until", "", "exclusive JST date YYYY-MM-DD")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *week != "" && (*from != "" || *until != "") {
		return errors.New("choose -week or the -from/-until range")
	}
	var period usecase.RacingPeriod
	var err error
	switch *week {
	case "last":
	case "":
		period, err = usecase.RacingDates(*from, *until)
	default:
		period, err = usecase.TrialWeek(*week)
	}
	if err != nil {
		return errors.New("invalid JST date range")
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
	report, err := usecase.NewRacingRead(infrastructure.NewRacingReadRepository(db)).TrialReport(ctx, period, *week == "last")
	if err != nil {
		if errors.Is(err, usecase.ErrFinanceInvariant) {
			return usecase.ErrFinanceInvariant
		}
		return errors.New("racing trial report failed")
	}
	return writeJSON(out, &report)
}
