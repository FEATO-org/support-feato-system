package main

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func TestRacingFailureFields(t *testing.T) {
	state := [5]byte{'4', '2', '0', '0', '0'}
	dbError := func(number uint16) error {
		return fmt.Errorf("wrapped sensitive context: %w", &mysql.MySQLError{
			Number: number, SQLState: state, Message: "sensitive SQL or credentials",
		})
	}
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"database", dbError(1142), "failure=database errno=1142 sqlstate=42000"},
		{"schema", dbError(1146), "failure=schema errno=1146 sqlstate=42000"},
		{"lock", dbError(1213), "failure=db_lock errno=1213 sqlstate=42000"},
		{"joined", errors.Join(usecase.ErrFinanceInvariant, dbError(1142)), "failure=invariant errno=1142 sqlstate=42000"},
		{"unknown state", &mysql.MySQLError{Number: 1045}, "failure=database errno=1045 sqlstate=unknown"},
		{"unsafe state", &mysql.MySQLError{Number: 1045, SQLState: [5]byte{'4', '2', '\n', '0', '0'}}, "failure=database errno=1045 sqlstate=unknown"},
		{"timeout", context.DeadlineExceeded, "failure=timeout"},
		{"shutdown", context.Canceled, "failure=shutdown"},
		{"dependency", errors.New("sensitive connection string"), "failure=dependency"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := racingFailureFields(tc.err); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
