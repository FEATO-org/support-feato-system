package config

import (
	"log"
	"os"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

var SCOOPS []string

func init() {
	SCOOPS = append(SCOOPS, "https://www.googleapis.com/auth/drive", "https://www.googleapis.com/auth/spreadsheets")
}

func NewOauth2() *oauth2.Config {
	return loadOauth2("/run/secrets/google_secret")
}

func loadOauth2(path string) *oauth2.Config {
	credentials, err := os.ReadFile(path)
	if err != nil {
		log.Printf("Unable to read client secret file: %v", err)
		return nil
	}

	config, err := google.ConfigFromJSON(credentials, SCOOPS...)
	if err != nil {
		log.Print("Unable to parse client secret file to config")
		return nil
	}

	return config
}
