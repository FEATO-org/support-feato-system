package main

import (
	"database/sql"
	"errors"

	"github.com/FEATO-org/support-feato-system/config"
)

// openRacingDB uses the same SFS database settings as the bot. The override is
// intended for explicitly selected isolated or maintenance databases only.
func openRacingDB(getenv func(string) string) (*sql.DB, error) {
	dsn := getenv("RACING_DB_DSN")
	if dsn == "" {
		return config.NewDBWithEnv(getenv)
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, errors.New("invalid database connection settings")
	}
	return db, nil
}
