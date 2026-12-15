package config

import (
	"net/http"
	"time"
)

type P2PEarthquake struct {
	WebSocketURL string
	Client       *http.Client
}

func NewP2PEarthquake() *P2PEarthquake {
	webSocketURL := "wss://api.p2pquake.net/v2/ws"
	client := &http.Client{
		Timeout: 10 * time.Second,
	}
	return &P2PEarthquake{
		WebSocketURL: webSocketURL,
		Client:       client,
	}
}
