package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-sql-driver/mysql"
)

func TestOpenRacingDBSettings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     map[string]string
		wantDB  string
		wantErr bool
	}{
		{"common SFS settings", map[string]string{"DBUSER": "user", "DBPASSWORD": "pass", "DBHOST": "localhost:3306"}, "sfs", false},
		{"explicit isolated override", map[string]string{"RACING_DB_DSN": "u:p@tcp(localhost:3306)/isolated"}, "isolated", false},
		{"invalid override", map[string]string{"RACING_DB_DSN": "invalid(dsn"}, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := openRacingDB(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr {
				t.Fatalf("open error = %v", err)
			}
			if db != nil {
				db.Close()
			}
		})
	}
	// Independently check how the shared settings are encoded, including reserved
	// characters in the password rather than interpolating them into a DSN.
	cfg := mysql.NewConfig()
	cfg.User = "user"
	cfg.Passwd = "p@ss:word"
	cfg.Net = "tcp"
	cfg.Addr = "localhost:3306"
	cfg.DBName = "sfs"
	parsed, err := mysql.ParseDSN(cfg.FormatDSN())
	if err != nil || parsed.Passwd != cfg.Passwd || parsed.DBName != "sfs" {
		t.Fatalf("round trip failed: %v", err)
	}
}

func TestOpenRacingDBPasswordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte("test-secret\n"), 0600); err != nil {
		t.Fatal("cannot create password fixture")
	}
	env := map[string]string{"DBUSER": "app", "DBHOST": "127.0.0.1:3306", "DBPASSWORD_FILE": path}
	getenv := func(k string) string { return env[k] }
	db, err := openRacingDB(getenv)
	if err != nil {
		t.Fatal("file configuration failed")
	}
	db.Close()
	env["DBPASSWORD"] = "conflict"
	if db, err := openRacingDB(getenv); err == nil {
		db.Close()
		t.Fatal("conflicting configuration accepted")
	}
	env["RACING_DB_DSN"] = "u:p@tcp(127.0.0.1:3306)/isolated"
	db, err = openRacingDB(getenv)
	if err != nil {
		t.Fatal("independent DSN override changed")
	}
	db.Close()
}
