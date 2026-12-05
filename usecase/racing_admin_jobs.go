package usecase

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/repository"
)

// RacingAdminJob is a durable, idempotent generation or diagnostic request.
// Seed is private and must never be rendered to Discord.
type RacingAdminJob struct {
	InteractionID, GuildID, ActorID, Kind, Subject string
	Seed                                           int64
	SeedProvided                                   bool
	Status, LeaseToken, Result                     string
}

type RacingAdminJobStore interface {
	EnqueueAdminJob(context.Context, RacingAdminJob) error
	ClaimAdminJob(context.Context) (RacingAdminJob, bool, error)
	FinishAdminJob(context.Context, RacingAdminJob, string, bool) error
}

type RacingAdminJobs struct {
	store      RacingAdminJobStore
	racing     *Racing
	finance    *RacingFinance
	operations *RacingOperations
	read       *RacingRead
}

func NewRacingAdminJobs(store RacingAdminJobStore, racing *Racing, finance *RacingFinance) *RacingAdminJobs {
	return &RacingAdminJobs{store: store, racing: racing, finance: finance}
}

// SetOperations enables bounded recovery jobs through the same operations path.
func (s *RacingAdminJobs) SetOperations(operations *RacingOperations) { s.operations = operations }
func (s *RacingAdminJobs) SetRead(read *RacingRead)                   { s.read = read }
func (s *RacingAdminJobs) Enqueue(ctx context.Context, job RacingAdminJob) error {
	if job.InteractionID == "" || job.GuildID == "" || job.ActorID == "" {
		return errors.New("invalid administrative job actor")
	}
	switch job.Kind {
	case "init", "audit", "reconcile":
		if job.Subject != "" {
			return errors.New("invalid administrative job subject")
		}
	case "schedule", "report":
		if _, err := financeWeek(job.Subject); err != nil {
			return err
		}
	default:
		return errors.New("invalid administrative job kind")
	}
	if !job.SeedProvided {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return err
		}
		job.Seed = int64(binary.LittleEndian.Uint64(b[:]))
	}
	return s.store.EnqueueAdminJob(ctx, job)
}

// RunOne is called by a bounded polling worker; no interaction token is retained.
// Generation retries adopt immutable existing data rather than overwriting it.
func (s *RacingAdminJobs) RunOne(ctx context.Context) (bool, error) {
	job, ok, err := s.store.ClaimAdminJob(ctx)
	if err != nil || !ok {
		return ok, err
	}
	result := "完了しました。"
	switch job.Kind {
	case "init":
		v, e := s.racing.Initialize(ctx, job.Seed, false)
		if errors.Is(e, repository.ErrRacingMasterExists) {
			result = "既存のマスターを採用しました。"
			e = nil
		} else if e == nil {
			result = fmt.Sprintf("マスターを初期化しました。競走馬 %d 頭、調教師 %d 人。", len(v.Master.Horses), len(v.Master.Trainers))
		}
		err = e
	case "schedule":
		week, e := financeWeek(job.Subject)
		if e == nil {
			_, e = s.racing.ConfirmWeek(ctx, week, job.Seed, false)
		}
		if errors.Is(e, repository.ErrRacingWeekExists) {
			result = "既存の番組を採用しました。"
			e = nil
		} else if e == nil {
			result = "番組を確定しました。"
		}
		err = e
	case "audit":
		var a FinanceAudit
		a, err = s.finance.Audit(ctx)
		if err == nil {
			result = fmt.Sprintf("照合: 口座 %d、台帳 %d、不一致 %d。", a.Accounts, a.Entries, a.BalanceMismatches+a.HeldMismatches+a.SettlementMismatches)
		}
	case "reconcile":
		if s.operations == nil {
			err = errors.New("operations unavailable")
			break
		}
		var status RacingOperationsStatus
		status, err = s.operations.Status(ctx)
		if err == nil {
			status, err = s.operations.Reconcile(ctx, status.Mode == RacingActive)
		}
		if err == nil {
			result = fmt.Sprintf("再照合済み。状態 %s、次競走 %s。", status.Mode, status.NextRaceID)
		}
	case "report":
		if s.read == nil {
			err = errors.New("report unavailable")
			break
		}
		var period RacingPeriod
		period, err = TrialWeek(job.Subject)
		if err == nil {
			var report RacingTrial
			report, err = s.read.TrialReport(ctx, period, false)
			if err == nil {
				result = fmt.Sprintf("試験集計 %s: 成立 %d、中止返還 %d、精算待ち %d、参加口座 %d。", job.Subject, report.Completed, report.Refunded, report.AwaitingSettlement, report.Participation.Accounts)
			}
		}
	default:
		err = errors.New("unknown job kind")
	}
	if err != nil {
		result = "処理に失敗しました。状態を確認してから再実行してください。"
	}
	// A lost lease prevents an old worker overwriting a newer worker's outcome.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if finishErr := s.store.FinishAdminJob(finishCtx, job, result, err == nil); finishErr != nil {
		return true, finishErr
	}
	return true, nil
}

// Administrative jobs are intentionally retried after a worker's lease expires.
const RacingAdminJobLease = 6 * time.Minute

// RacingAdminConfirmation binds a private confirmation to its actor and scope.
type RacingAdminConfirmation struct {
	Token, GuildID, ChannelID, ActorID, Payload string
}
