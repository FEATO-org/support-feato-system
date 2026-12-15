package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/model"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/go-sql-driver/mysql"
)

func systemUserTestDSN(dsn string) bool {
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.Net != "tcp" || !strings.HasPrefix(cfg.DBName, "sfs_system_user_test_") ||
		strings.Contains(dsn, "?") {
		return false
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func TestSystemUserDSNGuard(t *testing.T) {
	for dsn, want := range map[string]bool{
		"user@tcp(127.0.0.1:3364)/sfs_system_user_test_64":                true,
		"user@tcp([::1]:3364)/sfs_system_user_test_64":                    true,
		"user@tcp(127.0.0.1:3364)/sfs":                                    false,
		"user@tcp(192.0.2.1:3364)/sfs_system_user_test_64":                false,
		"user@unix(/tmp/mysql.sock)/sfs_system_user_test_64":              false,
		"user@tcp(127.0.0.1:3364)/sfs_system_user_test_64?parseTime=true": false,
	} {
		if systemUserTestDSN(dsn) != want {
			t.Errorf("unexpected guard result: %s", dsn)
		}
	}
}

// 現行DDLを適用した専用DBのみ。観測用の接続を先に確保し、登録トランザクションとは共有しない。
func systemUserDatabase(t *testing.T) (*sql.DB, *sql.Conn) {
	t.Helper()
	dsn := os.Getenv("SFS_SYSTEM_USER_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_SYSTEM_USER_TEST_DSN to an empty local MariaDB with db/schema.sql")
	}
	if !systemUserTestDSN(dsn) {
		t.Fatal("require a loopback TCP DSN for sfs_system_user_test_* without parameters")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	t.Cleanup(func() { db.Close() })
	ctx := t.Context()
	observer, err := db.Conn(ctx)
	if err != nil {
		t.Fatal("cannot connect to test MariaDB")
	}
	t.Cleanup(func() { observer.Close() })
	var version string
	var locked, tables int
	err = observer.QueryRowContext(ctx, `SELECT VERSION(), GET_LOCK(CONCAT('test:', DATABASE()), 1),
		(SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()
		AND TABLE_NAME IN ('system_users','guilds','system_user_guilds') AND ENGINE = 'InnoDB')`).Scan(&version, &locked, &tables)
	if err != nil || !strings.Contains(version, "MariaDB") || locked != 1 || tables != 3 {
		t.Fatalf("expected an exclusive MariaDB fixture with InnoDB tables (lock=%d, tables=%d): %v", locked, tables, err)
	}
	t.Cleanup(func() {
		// サーバー側の切断処理が完了する前に次の反復が始まるため、接続終了に頼らず解放する。
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var released int
		if err := observer.QueryRowContext(ctx, "SELECT RELEASE_LOCK(CONCAT('test:', DATABASE()))").Scan(&released); err != nil || released != 1 {
			t.Errorf("release test fixture lock: released=%d err=%v", released, err)
		}
	})
	assertSystemUserCounts(t, observer, 0, 0, 0)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// 本テストの合成IDだけを削除。スキーマや他機能のデータには触れない。
		for _, q := range []string{
			`DELETE l FROM system_user_guilds l JOIN system_users u ON u.id=l.system_user_id WHERE u.discord_id LIKE '6400%'`,
			`DELETE FROM system_users WHERE discord_id LIKE '6400%'`,
			`DELETE FROM guilds WHERE discord_id LIKE '6400%'`,
		} {
			if _, err := observer.ExecContext(ctx, q); err != nil {
				t.Errorf("clean system user fixture: %v", err)
			}
		}
	})
	return db, observer
}

func assertSystemUserCounts(t *testing.T, observer *sql.Conn, users, guilds, links int) {
	t.Helper()
	var u, g, l int
	err := observer.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM system_users),
		(SELECT COUNT(*) FROM guilds), (SELECT COUNT(*) FROM system_user_guilds)`).Scan(&u, &g, &l)
	if err != nil || u != users || g != guilds || l != links {
		t.Fatalf("users/guilds/links = %d/%d/%d, want %d/%d/%d: %v", u, g, l, users, guilds, links, err)
	}
}

func assertSystemUserStored(t *testing.T, observer *sql.Conn, got *model.SystemUser, guilds ...model.Guild) {
	t.Helper()
	if got == nil || got.Id <= 0 || len(got.Guilds) != len(guilds) {
		t.Fatalf("missing generated user ID or guilds: %+v", got)
	}
	for i, want := range guilds {
		want.Id = got.Guilds[i].Id
		var userID, name, guildID string
		var sheet sql.NullString
		err := observer.QueryRowContext(t.Context(), `SELECT u.discord_id,g.name,g.discord_id,g.sheet_id
		FROM system_users u JOIN system_user_guilds l ON l.system_user_id=u.id
		JOIN guilds g ON g.id=l.guild_id WHERE u.id=? AND g.id=?`, got.Id, want.Id).Scan(&userID, &name, &guildID, &sheet)
		if err != nil || want.Id <= 0 || got.Guilds[i] != want || userID != got.DiscordID || name != want.Name ||
			guildID != want.DiscordID || sheet.String != want.SheetID || sheet.Valid != (want.SheetID != "") {
			t.Fatalf("model/DB mismatch: %+v, %s %s %s %+v: %v", got, userID, name, guildID, sheet, err)
		}
	}
}

func TestSystemUserMariaDBRegistration(t *testing.T) {
	db, observer := systemUserDatabase(t)
	register := usecase.NewSystemUser(NewSystemUserRepository(db))
	for _, tc := range []struct{ user, guild, sheet string }{
		{"640001", "640011", ""},
		{"640002", "640012", "sheet-12"},
	} {
		want := model.Guild{DiscordID: tc.guild, Name: "登録先", SheetID: tc.sheet}
		got, err := register.CreateSystemUser(t.Context(), tc.user, tc.guild, tc.sheet, want.Name)
		if err != nil {
			t.Fatal(err)
		}
		assertSystemUserStored(t, observer, got, want)
	}
	got, err := register.CreateSystemUser(t.Context(), "640003", "640012", "ignored", "別名")
	if err != nil {
		t.Fatal(err)
	}
	assertSystemUserStored(t, observer, got, model.Guild{DiscordID: "640012", Name: "登録先", SheetID: "sheet-12"})
	assertSystemUserCounts(t, observer, 3, 2, 3)
}

func requireRegistrationError(t *testing.T, err error, codes ...uint16) {
	t.Helper()
	var sqlErr *mysql.MySQLError
	if !errors.As(err, &sqlErr) || !slices.Contains(codes, sqlErr.Number) {
		t.Fatalf("expected MariaDB %v, got %v", codes, err)
	}
}

// SQL実行中に別接続から待機点を観測する。返却後に失敗時の入力不変性も確認する。
func beginRegistration(t *testing.T, ctx context.Context, db *sql.DB, input *model.SystemUser) func() (*model.SystemUser, error) {
	t.Helper()
	before := *input
	before.Guilds = slices.Clone(input.Guilds)
	done := make(chan struct{})
	var got *model.SystemUser
	var err error
	go func() {
		defer close(done)
		got, err = NewSystemUserRepository(db).Create(ctx, input)
	}()
	t.Cleanup(func() { <-done })
	return func() (*model.SystemUser, error) {
		t.Helper()
		<-done
		if err != nil && (got != nil || !reflect.DeepEqual(before, *input)) {
			t.Fatalf("failed registration returned or changed model: %+v %+v (%v)", got, input, err)
		}
		if err == nil && got != input {
			t.Fatal("successful registration did not publish the input model")
		}
		return got, err
	}
}

func TestSystemUserMariaDBRollback(t *testing.T) {
	db, observer := systemUserDatabase(t)
	ctx := t.Context()
	guild := model.Guild{DiscordID: "640011", Name: "登録先"}
	input := &model.SystemUser{DiscordID: "640001", Guilds: []model.Guild{guild, guild}}
	// 1件目の関連行まで成功してから、2件目が複合主キーに違反する。
	_, err := beginRegistration(t, ctx, db, input)()
	requireRegistrationError(t, err, 1062)
	assertSystemUserCounts(t, observer, 0, 0, 0)

	other := model.Guild{DiscordID: "640012", Name: "二つ目", SheetID: "sheet"}
	input.Guilds[1] = other
	got, err := beginRegistration(t, ctx, db, input)()
	if err != nil {
		t.Fatal(err)
	}
	assertSystemUserStored(t, observer, got, guild, other)
	duplicate := &model.SystemUser{DiscordID: input.DiscordID, Guilds: []model.Guild{{DiscordID: "640013"}}}
	_, err = beginRegistration(t, ctx, db, duplicate)()
	requireRegistrationError(t, err, 1062)
	assertSystemUserCounts(t, observer, 1, 2, 2)
}

// 対象は専用DB・同じ接続ユーザーのSQL件数だけ。sleepの長さに依存せず待機点を確認する。
func waitRegistrationSQL(t *testing.T, observer *sql.Conn, insert string, want int) {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		var n int
		err := observer.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM information_schema.PROCESSLIST
			WHERE DB=DATABASE() AND ID<>CONNECTION_ID() AND LOCATE(?,INFO)>0`, insert).Scan(&n)
		if err != nil {
			t.Fatal(err)
		}
		if n == want {
			return
		}
		select {
		case <-timeout.C:
			t.Fatalf("%s: observed %d concurrent statements, want %d", insert, n, want)
		case <-ticker.C:
		}
	}
}

func registrationLock(t *testing.T, db *sql.DB, query string) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	if _, err := tx.ExecContext(t.Context(), query); err != nil {
		t.Fatal(err)
	}
	return tx
}

func TestSystemUserMariaDBForeignKeyFailure(t *testing.T) {
	t.Run("default", func(t *testing.T) { checkSystemUserForeignKey(t, false) })
	t.Run("read-committed", func(t *testing.T) { checkSystemUserForeignKey(t, true) })
}

func checkSystemUserForeignKey(t *testing.T, readCommitted bool) {
	db, observer := systemUserDatabase(t)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO guilds(name,discord_id) VALUES ('old','640012')`); err != nil {
		t.Fatal(err)
	}
	// 未コミットの削除前のGuildが参照でき、関連行のFK検査で待つ。そこで削除を確定する。
	tx := registrationLock(t, db, `DELETE FROM guilds WHERE discord_id='640012'`)
	if readCommitted {
		// 観測・削除用の2接続を確保済み。残る1接続の次の登録だけをREAD COMMITTEDにする。
		db.SetMaxOpenConns(3)
		if _, err := db.ExecContext(t.Context(), "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
			t.Fatal(err)
		}
	}
	input := &model.SystemUser{DiscordID: "640001", Guilds: []model.Guild{{DiscordID: "640012"}}}
	finish := beginRegistration(t, t.Context(), db, input)
	waitRegistrationSQL(t, observer, "INSERT INTO system_user_guilds", 1)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, err := finish()
	if readCommitted {
		requireRegistrationError(t, err, 1452)
	} else {
		// 既定のREPEATABLE READでは、FKエラーより先にスナップショット競合を検出する場合がある。
		requireRegistrationError(t, err, 1020, 1452)
	}
	assertSystemUserCounts(t, observer, 0, 0, 0)
}

func TestSystemUserMariaDBCancellation(t *testing.T) {
	db, observer := systemUserDatabase(t)
	tx := registrationLock(t, db, `SELECT system_user_id FROM system_user_guilds FOR UPDATE`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	input := &model.SystemUser{DiscordID: "640001", Guilds: []model.Guild{{DiscordID: "640011"}}}
	finish := beginRegistration(t, ctx, db, input)
	waitRegistrationSQL(t, observer, "INSERT INTO system_user_guilds", 1)
	assertSystemUserCounts(t, observer, 0, 0, 0)
	cancel()
	_, err := finish()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	assertSystemUserCounts(t, observer, 0, 0, 0)
}

func TestSystemUserMariaDBConcurrent(t *testing.T) {
	for _, sameUser := range []bool{true, false} {
		name := "different-users"
		if sameUser {
			name = "same-user"
		}
		t.Run(name, func(t *testing.T) {
			db, observer := systemUserDatabase(t)
			ctx := t.Context()
			// 空のTEXT UNIQUE索引では別ユーザーでも先に競合するため、既存ユーザーを配置する。
			if _, err := db.ExecContext(ctx, `INSERT INTO system_users(discord_id) VALUES
				('640020'),('640030'),('640040'),('640050'),('640060'),('640070'),('640080'),('640090')`); err != nil {
				t.Fatal(err)
			}
			tx := registrationLock(t, db, `SELECT id FROM guilds FOR UPDATE`)
			guild := model.Guild{DiscordID: "640011", Name: "登録先"}
			start := func(id string) func() (*model.SystemUser, error) {
				return beginRegistration(t, ctx, db, &model.SystemUser{DiscordID: id, Guilds: []model.Guild{guild}})
			}
			first := start("640013")
			waitRegistrationSQL(t, observer, "INSERT INTO guilds", 1)
			secondID := "640047"
			if sameUser {
				secondID = "640013"
			}
			second := start(secondID)
			if sameUser {
				waitRegistrationSQL(t, observer, "INSERT INTO system_users", 1)
			} else {
				waitRegistrationSQL(t, observer, "INSERT INTO guilds", 2)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			a, err := first()
			if err != nil {
				t.Fatal(err)
			}
			assertSystemUserStored(t, observer, a, guild)
			b, err := second()
			if sameUser {
				requireRegistrationError(t, err, 1062)
				assertSystemUserCounts(t, observer, 9, 1, 1)
				return
			}
			// 現行DDLの既知の重複を正確に再現する。UNIQUE導入時には1件の共有を検証する形に更新する。
			if err != nil {
				t.Fatal(err)
			}
			assertSystemUserStored(t, observer, b, guild)
			if a.Id == b.Id || a.Guilds[0].Id == b.Guilds[0].Id {
				t.Fatal("expected distinct users and duplicate guild rows")
			}
			assertSystemUserCounts(t, observer, 10, 2, 2)
		})
	}
}
