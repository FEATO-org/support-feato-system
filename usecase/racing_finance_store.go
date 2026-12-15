package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

var (
	ErrFinanceMissing    = errors.New("racing finance record not found")
	ErrFinanceConflict   = errors.New("racing finance request conflicts with a saved operation")
	ErrFinanceState      = errors.New("racing finance operation is unavailable in the current state")
	ErrBettingClosed     = errors.New("racing betting is closed")
	ErrInvalidBet        = errors.New("invalid racing bet")
	ErrParticipation     = errors.New("FGB participation and current consent are required")
	ErrInsufficientFunds = errors.New("insufficient available FGB funds")
	ErrFinanceInvariant  = errors.New("racing finance invariant violated")
	ErrRaceCannotStart   = fmt.Errorf("%w: racing start would violate the recovery constraints", ErrFinanceState)
)

type RacingFinanceStore interface {
	// Transact serializes finance mutations, rolls back on any error and supplies
	// a database clock captured after taking the lock.
	Transact(context.Context, func(RacingFinanceTx) error) error
}

type RacingFinanceTx interface {
	Now() time.Time
	Master() (racing.Master, error)
	Schedule(week string) (racing.Schedule, error)
	Account(user string) (FinanceAccount, error)
	Accounts() ([]FinanceAccount, error)
	JoinedAt(user string, at time.Time) (bool, error)
	LastPurchaseAt(user string, at time.Time) (time.Time, error)
	BalanceAt(user string, at time.Time) (fgb.Balances, error)
	SaveAccount(FinanceAccount) error
	SaveRankingConsent(user, alias string) error
	Race(id string) (FinanceRace, error)
	LatestRace() (FinanceRace, error)
	PreviousStarts(horseIDs []int) (map[int]time.Time, error)
	SaveRace(FinanceRace) error
	CurrentTickets(raceID, user string) ([]FinanceTicket, error)
	RaceTickets(raceID string) ([]FinanceTicket, error)
	WeeklyBonusTickets(week string) ([]FinanceTicket, error)
	WeeklyBonusAuthorization() (WeeklyBonusPolicy, time.Time, error)
	ValidateSettlementLedger(raceID string) error
	InsertTicket(FinanceTicket) (int64, error)
	FinishTicket(id int64, status string, payout int64, resultID string) error
	Receipt(key string) (FinanceReceipt, error)
	InsertReceipt(FinanceReceipt) error
	AppendLedger(FinanceLedgerEntry) error
	Audit() (FinanceAudit, error)
}

const FGBConsentVersion = "2"

type FinanceAccount struct {
	User                           string
	Balance                        fgb.Balances
	Opened, JoinedAt, LastPurchase time.Time
	Joined                         bool
	ConsentVersion                 string
	Role                           fgb.Role
	LastSettlementWeek             string
}

func (a FinanceAccount) Active(at time.Time) bool {
	return fgb.Active(a.Joined, a.Opened, a.LastPurchase, at)
}

type FinanceRaceState string

const (
	BettingOpen     FinanceRaceState = "BettingOpen"
	BettingClosed   FinanceRaceState = "BettingClosed"
	Running         FinanceRaceState = "Running"
	ResultConfirmed FinanceRaceState = "ResultConfirmed"
	Settled         FinanceRaceState = "Settled"
	Cancelled       FinanceRaceState = "Cancelled"
	Refunded        FinanceRaceState = "Refunded"
)

const (
	TicketOpen      = "open"
	TicketCancelled = "cancelled"
	TicketReplaced  = "replaced"
	TicketLost      = "lost"
	TicketWon       = "won"
	TicketRefunded  = "refunded"
)

type FinanceCondition struct {
	PreviousStartUnknown bool `json:"-"`
	HorseID              int
	PreviousStart        time.Time
	Seed                 int64
	Snapshot             racing.ConditionSnapshot
}

type FinanceRace struct {
	ID, Week                          string
	Slot                              int
	State                             FinanceRaceState
	OpenedAt                          time.Time
	ResultReadyAt                     time.Time `json:"-"` // 保存された結果確定時刻。精算・通知の時刻ではない。
	PreActivationSkip                 bool
	Scheduled, ActualStart, SettledAt time.Time
	MasterVersion, ScheduleVersion    string
	Input                             *racing.EngineInput
	Conditions                        []FinanceCondition
	Odds                              *racing.OddsSnapshot
	Result                            *racing.EngineResult
	ResultID, CancellationReason      string
}

type FinanceTicket struct {
	ID                                     int64
	RaceID, User                           string
	HorseID, OddsTenths                    int
	Kind                                   racing.StandardKind
	Selection                              []int
	SelectionKey, OddsVersion, RuleVersion string
	Stake, Payout                          int64
	Status, ResultID                       string
	Created                                time.Time
}

type FinanceReceipt struct {
	Key, Fingerprint string
	Response         json.RawMessage
	At               time.Time
}

type FinanceLedgerEntry struct {
	User, Kind, Reference, Reason, Actor string
	Delta                                fgb.Delta
	Before, After                        fgb.Balances
	At                                   time.Time
}

type FinanceAudit struct {
	Accounts, Entries, OpenTickets                          int64
	BalanceMismatches, HeldMismatches, SettlementMismatches int64
}
