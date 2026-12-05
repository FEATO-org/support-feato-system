package config

import "time"

const RacingInteractionTimeout = 20 * time.Second

type RacingOperationsConfig struct {
	Poll, FinanceTimeout, DeliveryTimeout, RetryMax time.Duration
}

func DefaultRacingOperationsConfig() RacingOperationsConfig {
	return RacingOperationsConfig{
		Poll: 5 * time.Second, FinanceTimeout: 20 * time.Second, DeliveryTimeout: 75 * time.Second, RetryMax: time.Minute,
	}
}
