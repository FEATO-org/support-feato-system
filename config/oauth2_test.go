package config

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadOauth2Failure(t *testing.T) {
	dir := t.TempDir()
	malformed := filepath.Join(dir, "malformed.json")
	if err := os.WriteFile(malformed, []byte("not valid JSON"), 0600); err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })

	tests := []struct {
		path string
		want string
	}{
		{filepath.Join(dir, "missing.json"), "Unable to read client secret file"},
		{malformed, "Unable to parse client secret file to config"},
	}
	for _, tc := range tests {
		output.Reset()
		if got := loadOauth2(tc.path); got != nil {
			t.Fatal("invalid credentials must return nil")
		}
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		if len(lines) != 1 || !strings.Contains(lines[0], tc.want) {
			t.Fatalf("expected one diagnostic containing %q, got %q", tc.want, output.String())
		}
	}
}
