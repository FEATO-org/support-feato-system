package interfaces

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
)

func TestDiscordCommandFields(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "status=ok"},
		{context.Canceled, "failure=canceled"},
		{context.DeadlineExceeded, "failure=timeout"},
		{&net.DNSError{Name: "secret", IsTimeout: true}, "failure=timeout"},
		{&net.DNSError{Name: "secret"}, "failure=network"},
		{errors.New("secret HTTP 400 code=50035"), "failure=unknown"},
		{&discordgo.RESTError{}, "failure=discord"},
		{&discordgo.RESTError{Message: &discordgo.APIErrorMessage{Code: 50035, Message: "secret"}}, "failure=discord discord_code=50035"},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 401}}, "failure=unauthorized http_status=401"},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 429}}, "failure=rate_limit http_status=429"},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 502}}, "failure=server http_status=502"},
		{&discordgo.RESTError{Response: &http.Response{StatusCode: 900}, Message: &discordgo.APIErrorMessage{Code: -1}}, "failure=discord"},
	} {
		err := tc.err
		if err != nil {
			err = errors.Join(errors.New("secret DSN"), err)
		}
		got := DiscordCommandFields("create", "fgb", 120*time.Millisecond, err)
		if got != "operation=create command=fgb "+tc.want+" elapsed=120ms" {
			t.Errorf("got %q, want %s", got, tc.want)
		}
	}
	if got := DiscordCommandFields("secret", "race\nsecret", 0, nil); got != "operation=unknown command=unknown status=ok elapsed=0s" {
		t.Errorf("unexpected fields: %s", got)
	}
}
