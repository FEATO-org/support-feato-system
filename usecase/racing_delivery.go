package usecase

import (
	"context"
	"errors"
	"time"
)

var (
	ErrDeliveryLease      = errors.New("racing delivery lease expired")
	ErrDeliveryOutOfScope = errors.New("racing delivery no longer applies")
)

type RacingDeliveryJob struct {
	Key, Kind, Subject, Destination string
	Token, MessageID                string
	Attempts, Stage                 int
	SendUncertain                   bool
	ResultPublished                 bool
	ManualRetry                     bool
	PublishedAt                     time.Time
	Created                         time.Time
}

type RacingDeliveryStore interface {
	Reconcile(context.Context, string, string, string, bool, bool) error
	Claim(context.Context, time.Duration, string, string, string) (RacingDeliveryJob, bool, error)
	Checkpoint(context.Context, RacingDeliveryJob) error
	Finish(context.Context, RacingDeliveryJob, string, time.Duration) error
}
