package config

import (
	"database/sql"
	"errors"
	"os"

	"github.com/go-sql-driver/mysql"
)

var (
	DB_USER     = os.Getenv("DBUSER")
	DB_PASSWORD = os.Getenv("DBPASSWORD")
	DB_HOST     = os.Getenv("DBHOST")
)

// NewDB opens the SFS database using the common bot settings.
func NewDB() (*sql.DB, error) { return openSFSDB(DB_USER, DB_PASSWORD, DB_HOST) }

// NewDBWithEnv uses the same SFS connection for tools with injected settings.
func NewDBWithEnv(getenv func(string) string) (*sql.DB, error) {
	return openSFSDB(getenv("DBUSER"), getenv("DBPASSWORD"), getenv("DBHOST"))
}
func openSFSDB(user, password, host string) (*sql.DB, error) {
	cfg := mysql.NewConfig()
	cfg.User = user
	cfg.Passwd = password
	cfg.Net = "tcp"
	cfg.Addr = host
	cfg.DBName = "sfs"
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return nil, errors.New("invalid database connection settings")
	}
	return db, nil
}
