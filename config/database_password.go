package config

import (
	"errors"
	"io"
	"os"
	"strings"
)

// Bound the raw file size, including any trailing line endings.
const maxDBPasswordFileSize = 64 * 1024

func resolveDBPassword(getenv func(string) string) (string, error) {
	path, password := getenv("DBPASSWORD_FILE"), getenv("DBPASSWORD")
	switch {
	case path != "" && password != "":
		return "", errors.New("DBPASSWORD_FILE and DBPASSWORD are mutually exclusive")
	case path == "" && password == "":
		return "", errors.New("DBPASSWORD_FILE or DBPASSWORD is required")
	case path == "":
		// Preserve the legacy environment value exactly.
		return password, nil
	}

	// Do not include the configured path or raw OS errors in diagnostics.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("cannot read DBPASSWORD_FILE")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot read DBPASSWORD_FILE")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("cannot read DBPASSWORD_FILE")
	}
	if info.Size() > maxDBPasswordFileSize {
		return "", errors.New("DBPASSWORD_FILE is too large")
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxDBPasswordFileSize+1))
	if err != nil {
		return "", errors.New("cannot read DBPASSWORD_FILE")
	}
	if len(raw) > maxDBPasswordFileSize {
		return "", errors.New("DBPASSWORD_FILE is too large")
	}
	password = strings.TrimRight(string(raw), "\r\n")
	if password == "" || strings.ContainsAny(password, "\r\n\x00") {
		return "", errors.New("invalid DBPASSWORD_FILE contents")
	}
	return password, nil
}
