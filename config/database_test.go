package config

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewDBSharedSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(path, []byte(" test @:/ password \r\n"), 0600); err != nil {
		t.Fatal("cannot create password fixture")
	}
	t.Setenv("DBUSER", "app")
	t.Setenv("DBHOST", "127.0.0.1:3306")
	for _, tc := range []struct {
		name, password, file string
		fail                 bool
	}{
		{"legacy", "password", "", false},
		{"secret", "", path, false},
		{"conflict", "password", path, true},
		{"missing", "", "", true},
		{"bad file", "", path + ".missing", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DBPASSWORD", tc.password)
			t.Setenv("DBPASSWORD_FILE", tc.file)
			a, aErr := NewDB()
			b, bErr := NewDBWithEnv(os.Getenv)
			if a != nil {
				defer a.Close()
			}
			if b != nil {
				defer b.Close()
			}
			if (aErr != nil) != tc.fail || (bErr != nil) != tc.fail ||
				(a == nil) != tc.fail || (b == nil) != tc.fail {
				t.Fatal("unexpected connection initialization")
			}
			if tc.fail && aErr.Error() != bErr.Error() {
				t.Fatal("configuration errors differ")
			}
		})
	}
}

// Run only against an explicitly selected disposable MariaDB on loopback.
// Temporary tables are connection-local; no persistent schema or rows change.
func TestDBPasswordMariaDB(t *testing.T) {
	host := os.Getenv("SFS_DB_SECRET_TEST_HOST")
	if host == "" {
		t.Skip("set SFS_DB_SECRET_TEST_HOST for an isolated MariaDB")
	}
	address, _, err := net.SplitHostPort(host)
	if err != nil || net.ParseIP(address) == nil || !net.ParseIP(address).IsLoopback() {
		t.Fatal("test host must be a loopback IP with port")
	}
	user := os.Getenv("SFS_DB_SECRET_TEST_USER")
	path := os.Getenv("SFS_DB_SECRET_TEST_FILE")
	if user == "" || path == "" {
		t.Fatal("test user and password file are required")
	}
	// コンテナ試験では USER の上書きで本番イメージの設定不備を隠さない。
	if os.Getenv("SFS_DB_SECRET_TEST_NONROOT") == "true" {
		if os.Geteuid() == 0 {
			t.Fatal("DB probe must run as nonroot")
		}
		checkEnv := func() {
			if _, set := os.LookupEnv("DBPASSWORD"); set {
				t.Error("DBPASSWORD must not be exported by the image or file loader")
			}
		}
		checkEnv()
		t.Cleanup(checkEnv)
	}
	password, err := resolveDBPassword(func(k string) string {
		if k == "DBPASSWORD_FILE" {
			return path
		}
		return ""
	})
	if err != nil {
		t.Fatal("cannot load test password")
	}

	for _, tc := range []struct {
		name, password, file string
	}{
		{"environment", password, ""},
		{"file", "", path},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"DBUSER": user, "DBHOST": host, "DBPASSWORD": tc.password, "DBPASSWORD_FILE": tc.file}
			db, err := NewDBWithEnv(func(k string) string { return env[k] })
			if err != nil {
				t.Fatal("cannot initialize test DB")
			}
			defer db.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := db.PingContext(ctx); err != nil {
				t.Fatal("test database ping failed")
			}
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal("cannot reserve test connection")
			}
			defer conn.Close()
			var version, database string
			if err := conn.QueryRowContext(ctx, "SELECT VERSION(), DATABASE()").Scan(&version, &database); err != nil ||
				!strings.Contains(strings.ToLower(version), "mariadb") || database != "sfs" {
				t.Fatal("unexpected test database")
			}
			if _, err := conn.ExecContext(ctx, "CREATE TEMPORARY TABLE sfs_secret_probe (value INT NOT NULL)"); err != nil {
				t.Fatal("cannot create temporary test table")
			}
			if _, err := conn.ExecContext(ctx, "INSERT INTO sfs_secret_probe (value) VALUES (?)", 82); err != nil {
				t.Fatal("test write failed")
			}
			var value int
			if err := conn.QueryRowContext(ctx, "SELECT value FROM sfs_secret_probe").Scan(&value); err != nil || value != 82 {
				t.Fatal("test read failed")
			}
		})
	}
}
