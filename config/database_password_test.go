package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveDBPassword(t *testing.T) {
	const secret = " sentinel @:/%+ password "
	for _, tc := range []struct {
		name, env, contents, fileKind, want, wantError string
	}{
		{name: "legacy", env: secret, want: secret},
		{name: "legacy preserves whitespace and newline", env: " x\n ", want: " x\n "},
		{name: "file", contents: secret, fileKind: "file", want: secret},
		{name: "LF", contents: secret + "\n", fileKind: "file", want: secret},
		{name: "CRLF", contents: secret + "\r\n\r\n", fileKind: "file", want: secret},
		{name: "spaces only", contents: "  \n", fileKind: "file", want: "  "},
		{name: "conflict", env: secret, fileKind: "missing", wantError: "mutually exclusive"},
		{name: "unset", wantError: "is required"},
		{name: "missing", fileKind: "missing", wantError: "cannot read"},
		{name: "directory", fileKind: "directory", wantError: "cannot read"},
		{name: "unreadable", contents: secret, fileKind: "unreadable", wantError: "cannot read"},
		{name: "empty", fileKind: "file", wantError: "invalid"},
		{name: "line endings only", contents: "\r\n", fileKind: "file", wantError: "invalid"},
		{name: "embedded LF", contents: secret + "\nend", fileKind: "file", wantError: "invalid"},
		{name: "embedded CR", contents: secret + "\rend", fileKind: "file", wantError: "invalid"},
		{name: "NUL", contents: secret + "\x00", fileKind: "file", wantError: "invalid"},
		{name: "limit", contents: strings.Repeat("x", maxDBPasswordFileSize), fileKind: "file", want: strings.Repeat("x", maxDBPasswordFileSize)},
		{name: "oversize", contents: strings.Repeat("x", maxDBPasswordFileSize+1), fileKind: "file", wantError: "too large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"DBPASSWORD": tc.env}
			if tc.fileKind != "" {
				path := filepath.Join(t.TempDir(), "private-path-sentinel")
				env["DBPASSWORD_FILE"] = path
				switch tc.fileKind {
				case "file", "unreadable":
					if err := os.WriteFile(path, []byte(tc.contents), 0600); err != nil {
						t.Fatal("cannot create fixture")
					}
					if tc.fileKind == "unreadable" {
						if err := os.Chmod(path, 0000); err != nil {
							t.Fatal("cannot chmod fixture")
						}
						f, err := os.Open(path)
						if err == nil {
							f.Close()
							t.Skip("effective user can read mode 0000 files")
						}
					}
				case "directory":
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal("cannot create directory fixture")
					}
				}
			}
			got, err := resolveDBPassword(func(k string) string { return env[k] })
			if tc.wantError == "" {
				if err != nil || got != tc.want {
					t.Fatal("unexpected password resolution")
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantError) || got != "" {
				t.Fatal("unexpected error or nonempty password")
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "private-path-sentinel") {
				t.Fatal("secret or path leaked in error")
			}
		})
	}
}
