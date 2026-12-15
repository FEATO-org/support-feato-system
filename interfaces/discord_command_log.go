package interfaces

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/bwmarrin/discordgo"
)

// DiscordCommandFields はコマンド同期・終了時削除の安全な診断項目だけを返す。
// Discordから取得した名前やエラー文字列、URL、応答本文をそのまま出力しない。
func DiscordCommandFields(operation, command string, elapsed time.Duration, err error) string {
	switch operation {
	case "create", "list", "overwrite", "delete":
	default:
		operation = "unknown"
	}
	switch command {
	case "all", "core", "race", "fgb", "race-admin", "dice", "generate-character", "create-system-user", "race,fgb":
	default:
		command = "unknown"
	}
	result := "status=ok"
	if err != nil {
		result = discordCommandFailureFields(err)
	}
	return fmt.Sprintf("operation=%s command=%s %s elapsed=%s", operation, command, result, elapsed.Round(time.Millisecond))
}

func discordCommandFailureFields(err error) string {
	var rest *discordgo.RESTError
	var limited *discordgo.RateLimitError
	var network net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "failure=canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "failure=timeout"
	case errors.As(err, &limited):
		// v0.29.0 の RateLimitError は HTTP 応答も API コードも保持しない。
		return "failure=rate_limit"
	case errors.As(err, &rest) && rest != nil:
		status := 0
		if rest.Response != nil {
			status = rest.Response.StatusCode
		}
		failure := "discord"
		switch status {
		case http.StatusBadRequest:
			failure = "bad_request"
		case http.StatusUnauthorized:
			failure = "unauthorized"
		case http.StatusForbidden:
			failure = "forbidden"
		case http.StatusNotFound:
			failure = "not_found"
		case http.StatusTooManyRequests:
			failure = "rate_limit"
		default:
			if status >= 500 && status < 600 {
				failure = "server"
			}
		}
		fields := "failure=" + failure
		if status >= 100 && status < 600 {
			fields += fmt.Sprintf(" http_status=%d", status)
		}
		// Code のゼロ値は未取得と区別できない。ID相当の巨大な値も出さない。
		if msg := rest.Message; msg != nil && msg.Code > 0 && msg.Code <= 1<<31-1 {
			fields += fmt.Sprintf(" discord_code=%d", msg.Code)
		}
		return fields
	case errors.As(err, &network):
		if network.Timeout() {
			return "failure=timeout"
		}
		return "failure=network"
	default:
		// SDK の 502 再試行上限など、型が失われたエラーの本文は解析しない。
		return "failure=unknown"
	}
}
