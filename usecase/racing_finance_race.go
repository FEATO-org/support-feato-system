package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
)

type PublicFinanceEntry struct {
	HorseID, Number, Division, OddsTenths, TrainerID int
	Name, Sex, Trainer, Rank, Comment                string
}
type PublicFinanceRace struct {
	ID, Name, Course, Direction, Going, Grade string
	Distance, Division                        int
	Scheduled, Cutoff, ActualStart            time.Time
	State                                     FinanceRaceState
	PreActivationSkip                         bool
	Entries                                   []PublicFinanceEntry
	Result                                    *racing.PublicEngineResult
	Standard                                  *racing.PublicStandardOdds `json:",omitempty"`
}

func (r PublicFinanceRace) PurchaseLimit() int64 {
	if r.Standard != nil && r.Standard.Limit == fgb.StandardStakeLimit {
		return r.Standard.Limit
	}
	return fgb.LegacyStakeLimit
}

func (r FinanceRace) public() PublicFinanceRace {
	out := PublicFinanceRace{
		ID: r.ID, Scheduled: r.Scheduled.UTC(), Cutoff: r.Scheduled.Add(-5 * time.Minute).UTC(),
		ActualStart: r.ActualStart, State: r.State, PreActivationSkip: r.PreActivationSkip,
	}
	if r.Input != nil && r.Odds != nil {
		out.Standard = r.Odds.StandardPublic()
		in := r.Input
		out.Name, out.Course, out.Direction = in.Race.Name, in.Course.Name, in.Course.Direction
		out.Going, out.Grade, out.Distance, out.Division = in.Race.Going, in.Race.Grade, in.Race.Distance, in.Race.Division
		odds := make(map[int]racing.OddsEntry, len(r.Odds.Entries))
		for _, e := range r.Odds.Entries {
			odds[e.HorseID] = e
		}
		comments := make(map[int]string, len(r.Conditions))
		for _, c := range r.Conditions {
			comments[c.HorseID] = c.Snapshot.Comment
		}
		for _, e := range in.Entries {
			price := odds[e.Horse.ID]
			out.Entries = append(out.Entries, PublicFinanceEntry{
				HorseID: e.Horse.ID, Number: e.Number, Division: e.Horse.Division, OddsTenths: price.Tenths, TrainerID: e.Trainer.ID,
				Name: e.Horse.Name, Sex: e.Horse.Sex, Trainer: e.Trainer.Name, Rank: price.Rank, Comment: comments[e.Horse.ID],
			})
		}
	}
	if r.Result != nil {
		result := r.Result.Public()
		out.Result = &result
	}
	return out
}

// PublicFinanceRaceFromStored projects persisted race state for operational status.
func PublicFinanceRaceFromStored(r FinanceRace) PublicFinanceRace {
	return r.public()
}

func (s *RacingFinance) Race(ctx context.Context, id string) (PublicFinanceRace, error) {
	var r FinanceRace
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) (err error) {
		r, err = tx.Race(id)
		return err
	})
	return publicFinanceResult(r, err)
}

func finishedFinanceRace(r FinanceRace) bool { return r.State == Settled || r.State == Refunded }

func nextFinanceID(r FinanceRace) string {
	if r.Slot < 14 {
		return FinanceRaceID(r.Week, r.Slot+1)
	}
	monday, _ := financeWeek(r.Week)
	return FinanceRaceID(monday.AddDate(0, 0, 7).Format(financeDate), 1)
}

func (s *RacingFinance) newRace(tx RacingFinanceTx, id string) (FinanceRace, racing.Race, error) {
	var out FinanceRace
	week, slot, err := splitFinanceRaceID(id)
	if err != nil {
		return out, racing.Race{}, err
	}
	latest, err := tx.LatestRace()
	switch {
	case errors.Is(err, ErrFinanceMissing):
		// Start at the Monday slot of an explicitly selected management week.
		// Earlier schedules remain historical and have no finance records.
		monday, _ := financeWeek(week)
		late := !tx.Now().Before(monday.AddDate(0, 0, 7))
		earliest := monday.Add(-3 * time.Hour)
		if managed, ok := tx.(interface{ FirstManagedWeek() (string, error) }); ok {
			first, err := managed.FirstManagedWeek()
			if err != nil && !errors.Is(err, ErrFinanceMissing) {
				return out, racing.Race{}, err
			}
			if err == nil && first == week {
				late = false
				earliest = time.Time{}
			}
			if err == nil && first != week {
				return out, racing.Race{}, ErrFinanceState
			}
		}
		if slot != 1 || tx.Now().Before(earliest) || late {
			return out, racing.Race{}, ErrFinanceState
		}
	case err != nil:
		return out, racing.Race{}, err
	case !finishedFinanceRace(latest) || nextFinanceID(latest) != id:
		return out, racing.Race{}, ErrFinanceState
	case latest.Slot == 14:
		if _, err := weeklyWin5(tx, latest.Week); err != nil {
			return out, racing.Race{}, err
		}
		if _, err := tx.Receipt("weekly:" + latest.Week); err != nil {
			if errors.Is(err, ErrFinanceMissing) {
				err = ErrFinanceState
			}
			return out, racing.Race{}, err
		}
	}
	schedule, err := tx.Schedule(week)
	if err != nil {
		return out, racing.Race{}, err
	}
	if len(schedule.Races) != 14 || schedule.Week.In(financeJST).Format(financeDate) != week {
		return out, racing.Race{}, ErrFinanceInvariant
	}
	if latest.Slot == 14 {
		if validator, ok := tx.(interface{ ValidateRacingSuccessor(racing.Schedule) error }); ok {
			if err := validator.ValidateRacingSuccessor(schedule); err != nil {
				return out, racing.Race{}, err
			}
		}
	}
	planned := schedule.Races[slot-1]
	return FinanceRace{ID: id, Week: week, Slot: slot, Scheduled: planned.Start, ScheduleVersion: schedule.Version}, planned, nil
}

func (s *RacingFinance) Open(ctx context.Context, id string) (PublicFinanceRace, error) {
	var r FinanceRace
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		existing, err := tx.Race(id)
		if err == nil {
			if existing.Odds == nil {
				return ErrFinanceState
			}
			if err := ValidateFinanceOdds(existing); err != nil {
				return err
			}
			r = existing
			return nil
		}
		if !errors.Is(err, ErrFinanceMissing) {
			return err
		}
		p, err := racingPermission(tx)
		if err != nil {
			return err
		}
		if p.Mode != RacingActive {
			return ErrFinanceState
		}
		next, planned, err := s.newRace(tx, id)
		if err != nil {
			return err
		}
		if planned.Cancelled || !tx.Now().Before(planned.Start.Add(-5*time.Minute)) {
			return ErrBettingClosed
		}
		if err := s.freezeRace(tx, &next, planned); err != nil {
			return err
		}
		next.State, next.OpenedAt = BettingOpen, tx.Now()
		r = next
		return tx.SaveRace(r)
	})
	return publicFinanceResult(r, err)
}

func (s *RacingFinance) freezeRace(tx RacingFinanceTx, r *FinanceRace, planned racing.Race) error {
	master, err := tx.Master()
	if err != nil {
		return err
	}
	r.MasterVersion = master.Version
	in := racing.EngineInput{
		RaceID: r.ID, Race: planned, EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
	}
	in.Seed, err = s.raceSeed()
	if err != nil {
		return err
	}
	for _, c := range master.Courses {
		if c.ID == planned.CourseID {
			in.Course = c
			break
		}
	}
	horses := make(map[int]racing.Horse, len(master.Horses))
	for _, h := range master.Horses {
		horses[h.ID] = h
	}
	trainers := make(map[int]racing.Trainer, len(master.Trainers))
	for _, t := range master.Trainers {
		trainers[t.ID] = t
	}
	ids := make([]int, 0, len(planned.Entries))
	for _, e := range planned.Entries {
		ids = append(ids, e.HorseID)
	}
	previous, err := tx.PreviousStarts(ids)
	if err != nil {
		return err
	}
	for _, e := range planned.Entries {
		h, ok := horses[e.HorseID]
		t, knownTrainer := trainers[h.TrainerID]
		if !ok || !knownTrainer {
			return ErrFinanceInvariant
		}
		var prior *time.Time
		if value, exists := previous[h.ID]; exists {
			prior = &value
		}
		seed, err := s.raceSeed()
		if err != nil {
			return err
		}
		snapshot, err := racing.DrawSlotCondition(planned.Start, prior, t.Traits, seed)
		if err != nil {
			return err
		}
		in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: t, Number: e.Number, Condition: snapshot.Condition})
		r.Conditions = append(r.Conditions, FinanceCondition{HorseID: h.ID, PreviousStart: previous[h.ID], Seed: seed, Snapshot: snapshot})
	}
	odds, err := racing.CalculateOdds(in)
	if err != nil {
		return err
	}
	if settings, ok := tx.(interface {
		StandardSales() (racing.StandardSales, error)
	}); ok {
		sales, err := settings.StandardSales()
		if err != nil {
			return err
		}
		if sales.Profile != "" {
			if digest := racing.StandardProfileDigest(sales.Profile); digest == "" || digest != sales.ProfileDigest {
				return ErrFinanceInvariant
			}
			if err := racing.FreezeCertifiedOdds(&odds, sales, sales.Profile); err != nil {
				return fmt.Errorf("%w: standard prices cannot be certified", ErrFinanceInvariant)
			}
		} else if sales.MultiWin || sales.Place || sales.Quinella || sales.Exacta {
			return ErrFinanceState
		}
	}
	r.Input, r.Odds = &in, &odds
	return nil
}

func publicFinanceResult(r FinanceRace, err error) (PublicFinanceRace, error) {
	if err != nil {
		return PublicFinanceRace{}, err
	}
	return r.public(), nil
}

func (s *RacingFinance) raceCommand(ctx context.Context, id string, apply func(RacingFinanceTx, FinanceRace) (FinanceRace, error)) (PublicFinanceRace, error) {
	var r FinanceRace
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		if err := requireRaceProcessing(tx); err != nil {
			return err
		}
		existing, err := tx.Race(id)
		if err != nil {
			return err
		}
		r, err = apply(tx, existing)
		return err
	})
	return publicFinanceResult(r, err)
}

func (s *RacingFinance) Close(ctx context.Context, id string) (PublicFinanceRace, error) {
	return s.raceCommand(ctx, id, func(tx RacingFinanceTx, r FinanceRace) (FinanceRace, error) {
		if r.State != BettingOpen {
			if r.Odds != nil && !tx.Now().Before(r.Scheduled.Add(-5*time.Minute)) {
				return r, nil
			}
			return r, ErrFinanceState
		}
		if tx.Now().Before(r.Scheduled.Add(-5 * time.Minute)) {
			return r, ErrFinanceState
		}
		r.State = BettingClosed
		return r, tx.SaveRace(r)
	})
}

func (s *RacingFinance) Start(ctx context.Context, id string) (PublicFinanceRace, error) {
	return s.raceCommand(ctx, id, func(tx RacingFinanceTx, r FinanceRace) (FinanceRace, error) {
		if !r.ActualStart.IsZero() {
			if r.State == Running || r.State == ResultConfirmed || r.State == Settled {
				return r, nil
			}
			return r, ErrFinanceState
		}
		if r.State != BettingClosed || tx.Now().Before(r.Scheduled) {
			return r, ErrFinanceState
		}
		if err := validateStart(tx, r); err != nil {
			return r, err
		}
		r.State, r.ActualStart = Running, tx.Now()
		return r, tx.SaveRace(r)
	})
}

func validateStart(tx RacingFinanceTx, r FinanceRace) error {
	// A recovery run must leave the next slot available.
	next := racing.NextRaceSlot(r.Scheduled)
	if err := ValidateFinanceOdds(r); err != nil {
		return err
	}
	if !racing.SupportsMasterVersion(r.MasterVersion) || !racing.SupportsScheduleVersion(r.ScheduleVersion) ||
		len(r.Conditions) != len(r.Input.Entries) {
		return ErrFinanceInvariant
	}
	// Validate the frozen version and its input before recording a start.
	if err := racing.ValidateEngineInput(*r.Input); err != nil {
		return ErrFinanceInvariant
	}
	ids := make([]int, 0, len(r.Conditions))
	seen := make(map[int]bool, len(r.Conditions))
	conditions := make(map[int]racing.Condition, len(r.Conditions))
	for _, c := range r.Conditions {
		if c.HorseID <= 0 || seen[c.HorseID] || c.Snapshot.Version != racing.ConditionVersion {
			return ErrFinanceInvariant
		}
		seen[c.HorseID] = true
		conditions[c.HorseID] = c.Snapshot.Condition
		ids = append(ids, c.HorseID)
	}
	for _, entry := range r.Input.Entries {
		if !seen[entry.Horse.ID] || conditions[entry.Horse.ID] != entry.Condition {
			return ErrFinanceInvariant
		}
	}
	previous, err := tx.PreviousStarts(ids)
	if err != nil {
		return err
	}
	unsafe := !tx.Now().Before(next)
	for _, c := range r.Conditions {
		if !previous[c.HorseID].Equal(c.PreviousStart) {
			unsafe = true
		}
		if !c.PreviousStart.IsZero() && (!tx.Now().After(c.PreviousStart) ||
			tx.Now().In(financeJST).Format(financeDate) == c.PreviousStart.In(financeJST).Format(financeDate)) {
			unsafe = true
		}
	}
	// Check every confirmed later slot that the actual start can affect.
	week, slot, err := splitFinanceRaceID(r.ID)
	if err != nil {
		return ErrFinanceInvariant
	}
	previousID := FinanceRaceID(week, slot-1)
	if slot == 1 {
		monday, err := financeWeek(week)
		if err != nil {
			return ErrFinanceInvariant
		}
		previousID = FinanceRaceID(monday.AddDate(0, 0, -7).Format(financeDate), 14)
	}
	adjacent, err := tx.Race(previousID)
	switch {
	case err == nil && adjacent.State == Settled:
		if adjacent.Input == nil || adjacent.ActualStart.IsZero() {
			return ErrFinanceInvariant
		}
		for _, entry := range adjacent.Input.Entries {
			unsafe = unsafe || seen[entry.Horse.ID]
		}
	case err == nil && adjacent.State != Refunded:
		return ErrFinanceInvariant
	case errors.Is(err, ErrFinanceMissing):
		if slot != 1 {
			return ErrFinanceInvariant
		}
		if managed, ok := tx.(interface{ FirstManagedWeek() (string, error) }); ok {
			first, err := managed.FirstManagedWeek()
			if err != nil && !errors.Is(err, ErrFinanceMissing) {
				return err
			}
			if err == nil && first != week {
				return ErrFinanceInvariant
			}
		}
	case err != nil:
		return err
	}
	current, err := tx.Schedule(week)
	if err != nil {
		return err
	}
	if len(current.Races) != 14 || !current.Races[slot-1].Start.Equal(r.Scheduled) {
		return ErrFinanceInvariant
	}
	date, err := financeWeek(week)
	if err != nil {
		return ErrFinanceInvariant
	}
	following, err := tx.Schedule(date.AddDate(0, 0, 7).Format(financeDate))
	if err != nil && !errors.Is(err, ErrFinanceMissing) {
		return err
	}
	if err == nil && len(following.Races) != 14 {
		return ErrFinanceInvariant
	}
	known := append(append([]racing.Race(nil), current.Races[slot:]...), following.Races...)
	for _, planned := range known {
		if planned.Cancelled || (!planned.Start.Equal(next) && planned.Start.In(financeJST).Format(financeDate) != tx.Now().In(financeJST).Format(financeDate)) {
			continue
		}
		for _, entry := range planned.Entries {
			if seen[entry.HorseID] {
				unsafe = true
			}
		}
	}
	if unsafe {
		return ErrRaceCannotStart
	}
	return nil
}

// CancelUnstarted atomically excludes an already-started race from automatic cancellation.
func (s *RacingFinance) CancelUnstarted(ctx context.Context, id, reason string) (PublicFinanceRace, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 512 {
		return PublicFinanceRace{}, ErrFinanceState
	}
	var r FinanceRace
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		if err := requireRaceProcessing(tx); err != nil {
			return err
		}
		existing, err := tx.Race(id)
		switch {
		case errors.Is(err, ErrFinanceMissing):
			var planned racing.Race
			r, planned, err = s.newRace(tx, id)
			if err != nil {
				return err
			}
			if !planned.Cancelled && tx.Now().Before(planned.Start.Add(-5*time.Minute)) {
				return ErrFinanceState
			}
		case err != nil:
			return err
		case existing.State == Cancelled || existing.State == Refunded:
			r = existing
			return nil
		case existing.State == BettingClosed && existing.ActualStart.IsZero():
			r = existing
			if tx.Now().Before(r.Scheduled) {
				return ErrFinanceState
			}
			if err := validateStart(tx, r); !errors.Is(err, ErrRaceCannotStart) {
				if err != nil {
					return err
				}
				return ErrFinanceState
			}
		default:
			return ErrFinanceState
		}
		r.State, r.ResultID, r.CancellationReason = Cancelled, "cancel:"+id, reason
		return tx.SaveRace(r)
	})
	return publicFinanceResult(r, err)
}

func (s *RacingFinance) ConfirmResult(ctx context.Context, id string) (PublicFinanceRace, error) {
	return s.raceCommand(ctx, id, func(tx RacingFinanceTx, r FinanceRace) (FinanceRace, error) {
		if r.Result != nil {
			if r.State == ResultConfirmed || r.State == Settled {
				return r, nil
			}
			return r, ErrFinanceInvariant
		}
		if r.State != Running || r.Input == nil {
			return r, ErrFinanceState
		}
		out, err := racing.RunRace(*r.Input)
		if err != nil {
			return r, err
		}
		r.State, r.Result, r.ResultID = ResultConfirmed, &out, "result:"+id
		return r, tx.SaveRace(r)
	})
}

func (s *RacingFinance) CancelRace(ctx context.Context, id, reason string) (PublicFinanceRace, error) {
	return s.cancelRace(ctx, id, reason, RacingAdminActor{})
}

func (s *RacingFinance) CancelRaceAs(ctx context.Context, id, reason string, actor RacingAdminActor) (PublicFinanceRace, error) {
	if !snowflake(actor.UserID) || !snowflake(actor.GuildID) || !snowflake(actor.InteractionID) {
		return PublicFinanceRace{}, ErrFinanceState
	}
	return s.cancelRace(ctx, id, reason, actor)
}

func (s *RacingFinance) cancelRace(ctx context.Context, id, reason string, actor RacingAdminActor) (PublicFinanceRace, error) {
	if strings.TrimSpace(reason) == "" || len(reason) > 512 {
		return PublicFinanceRace{}, ErrFinanceState
	}
	var r FinanceRace
	err := s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		const operation = "cancel_race"
		var audit interface {
			AuthorizeRacingAdmin(RacingAdminActor, string) (bool, error)
			AuditRacingAdmin(RacingAdminActor, string, any, any) error
		}
		if actor.InteractionID != "" {
			var ok bool
			audit, ok = tx.(interface {
				AuthorizeRacingAdmin(RacingAdminActor, string) (bool, error)
				AuditRacingAdmin(RacingAdminActor, string, any, any) error
			})
			if !ok {
				return ErrFinanceState
			}
			replay, err := audit.AuthorizeRacingAdmin(actor, operation)
			if err != nil {
				return err
			}
			if replay {
				r, err = tx.Race(id)
				if err != nil {
					return err
				}
				if r.PreActivationSkip || r.CancellationReason != reason {
					return ErrFinanceConflict
				}
				return nil
			}
		}
		if err := requireRaceProcessing(tx); err != nil {
			return err
		}
		existing, err := tx.Race(id)
		switch {
		case errors.Is(err, ErrFinanceMissing):
			next, _, err := s.newRace(tx, id)
			if err != nil {
				return err
			}
			r = next
		case err != nil:
			return err
		case existing.State == Cancelled || existing.State == Refunded:
			r = existing
			if r.PreActivationSkip || r.CancellationReason != reason {
				return ErrFinanceConflict
			}
		case existing.State == BettingOpen || existing.State == BettingClosed || existing.State == Running:
			r = existing
		default:
			return ErrFinanceState
		}
		if r.State != Cancelled && r.State != Refunded {
			r.State, r.ResultID, r.CancellationReason = Cancelled, "cancel:"+id, reason
			if err := tx.SaveRace(r); err != nil {
				return err
			}
		}
		if audit != nil {
			return audit.AuditRacingAdmin(actor, operation, existing.State, map[string]any{"race": id, "state": r.State, "reason": reason})
		}
		return nil
	})
	return publicFinanceResult(r, err)
}

func (s *RacingFinance) SettleRace(ctx context.Context, id string) (PublicFinanceRace, error) {
	return s.raceCommand(ctx, id, func(tx RacingFinanceTx, r FinanceRace) (FinanceRace, error) {
		if finishedFinanceRace(r) {
			tickets, err := tx.RaceTickets(r.ID)
			if err != nil {
				return r, err
			}
			for _, ticket := range tickets {
				if ticket.Status == TicketOpen || r.PreActivationSkip {
					return r, ErrFinanceInvariant
				}
			}
			return r, nil
		}
		var finish []int
		var err error
		next := Refunded
		switch r.State {
		case ResultConfirmed:
			finish, err = FinanceFinishOrder(r)
			if err != nil {
				return r, err
			}
			next = Settled
		case Cancelled:
			if r.ResultID != "cancel:"+r.ID || r.Result != nil {
				return r, ErrFinanceInvariant
			}
		default:
			return r, ErrFinanceState
		}
		tickets, err := tx.RaceTickets(r.ID)
		if err != nil {
			return r, err
		}
		if r.Odds != nil || r.Input != nil || len(tickets) > 0 {
			if err := ValidateFinanceOdds(r); err != nil {
				return r, err
			}
		}
		if err := tx.ValidateSettlementLedger(r.ID); err != nil {
			return r, err
		}
		activeByUser := make(map[string][]FinanceTicket)
		for _, ticket := range tickets {
			if ticket.Status == TicketOpen {
				activeByUser[ticket.User] = append(activeByUser[ticket.User], ticket)
			}
		}
		for user, active := range activeByUser {
			if _, _, err := activeTicketTotals(active, r, user); err != nil {
				return r, err
			}
		}
		for _, ticket := range tickets {
			if ticket.Status != TicketOpen {
				continue
			}
			rule, err := ValidateFinanceTicket(ticket, r)
			if err != nil {
				return r, err
			}
			if err := settleFinanceTicket(tx, ticket, r.ResultID, rule, finish, FinancePurchaseLimit(r)); err != nil {
				return r, err
			}
		}
		r.State, r.SettledAt = next, tx.Now()
		return r, tx.SaveRace(r)
	})
}

func financeWeekBasis(r FinanceRace) time.Time {
	if r.SettledAt.After(r.Scheduled) {
		return r.SettledAt
	}
	return r.Scheduled
}

// pendingFinanceWeek is available only while the final settled slot still
// blocks the next one and the weekly settlement boundary has arrived.
func pendingFinanceWeek(tx RacingFinanceTx) (FinanceRace, error) {
	latest, err := tx.LatestRace()
	if errors.Is(err, ErrFinanceMissing) {
		return FinanceRace{}, nil
	}
	if err != nil {
		return FinanceRace{}, err
	}
	if latest.Slot != 14 || !finishedFinanceRace(latest) || tx.Now().Before(financeWeekBasis(latest)) {
		return FinanceRace{}, nil
	}
	_, err = tx.Receipt("weekly:" + latest.Week)
	if errors.Is(err, ErrFinanceMissing) {
		return latest, nil
	}
	return FinanceRace{}, err
}

// Daily loans and corrections wait for the weekly settlement receipt.
// Participation must remain available, so it completes the pending settlement
// before recording the user's new consent or opt-out in the same transaction.
func ensureFinanceWeekCurrent(tx RacingFinanceTx) error {
	latest, err := tx.LatestRace()
	if err != nil && !errors.Is(err, ErrFinanceMissing) {
		return err
	}
	if errors.Is(err, ErrFinanceMissing) {
		if managed, ok := tx.(interface{ FirstManagedWeek() (string, error) }); ok {
			first, lookupErr := managed.FirstManagedWeek()
			if lookupErr != nil && !errors.Is(lookupErr, ErrFinanceMissing) {
				return lookupErr
			}
			if lookupErr == nil && first < racing.WeekStart(tx.Now()).Format(financeDate) {
				return ErrFinanceState
			}
		}
	}
	if err == nil && latest.Week < racing.WeekStart(tx.Now()).Format(financeDate) {
		if latest.Slot != 14 || !finishedFinanceRace(latest) {
			return ErrFinanceState
		}
		if _, receiptErr := tx.Receipt("weekly:" + latest.Week); receiptErr != nil {
			if errors.Is(receiptErr, ErrFinanceMissing) {
				return ErrFinanceState
			}
			return receiptErr
		}
	}
	r, err := pendingFinanceWeek(tx)
	if err == nil && r.ID != "" {
		return ErrFinanceState
	}
	return err
}

func settlePendingFinanceWeek(tx RacingFinanceTx) error {
	r, err := pendingFinanceWeek(tx)
	if err != nil || r.ID == "" {
		if err != nil {
			return err
		}
		return ensureFinanceWeekCurrent(tx)
	}
	return settleFinanceWeek(tx, r)
}

func (s *RacingFinance) WeeklySettlement(ctx context.Context, week string) error {
	if _, err := financeWeek(week); err != nil {
		return err
	}
	return s.store.Transact(ctx, func(tx RacingFinanceTx) error {
		key := "weekly:" + week
		if replay, err := financeReplay(tx, key, "weekly settlement", nil); replay || err != nil {
			if err == nil {
				_, err = weeklyWin5(tx, week)
			}
			return err
		}
		if err := requireRaceProcessing(tx); err != nil {
			return err
		}
		r, err := tx.Race(FinanceRaceID(week, 14))
		if err != nil {
			return err
		}
		latest, err := tx.LatestRace()
		if err != nil {
			return err
		}
		if latest.ID != r.ID {
			return ErrFinanceInvariant
		}
		return settleFinanceWeek(tx, r)
	})
}

func settleFinanceWeek(tx RacingFinanceTx, race FinanceRace) error {
	basis := financeWeekBasis(race)
	if !finishedFinanceRace(race) || tx.Now().Before(basis) {
		return ErrFinanceState
	}
	// A legacy process could have made next-week financial changes while this
	// week was stalled. Current balances cannot safely reconstruct that order.
	if history, ok := tx.(interface {
		HasFinancialChanges(time.Time, time.Time) (bool, error)
	}); ok {
		week, err := financeWeek(race.Week)
		if err != nil {
			return err
		}
		boundary := week.AddDate(0, 0, 7)
		if basis.After(boundary) {
			changed, err := history.HasFinancialChanges(boundary, basis)
			if err != nil {
				return err
			}
			if changed {
				return ErrFinanceInvariant
			}
		}
	}
	accounts, err := tx.Accounts()
	if err != nil {
		return err
	}
	summary, totals, err := prepareWeeklyBonus(tx, race.Week)
	if err != nil {
		return err
	}
	key := "weekly:" + race.Week
	for _, a := range accounts {
		ref := key + ":" + a.User
		before := a.Role
		if !a.Active(basis) {
			if err := recordWeeklyRole(tx, ref, race.Week, a, before, "not_evaluated"); err != nil {
				return err
			}
			continue
		}
		// 確定週の報奨で完済できる口座も、この一回のロール判定で解除する。
		award, err := summary.award(tx, &a, totals[a.User])
		if err != nil {
			return err
		}
		d := fgb.Repay(a.Balance)
		if d.Debt != 0 {
			if err := writeFinanceLedger(tx, &a, "repayment", ref, "weekly settlement", "", d); err != nil {
				return err
			}
		}
		// Skipped weeks break a streak. Preserve the last desired role
		// across dormancy until an active weekly settlement or explicit leave.
		if last, err := financeWeek(a.LastSettlementWeek); err == nil &&
			last.AddDate(0, 0, 7).Format(financeDate) != race.Week {
			a.Role.Consecutive = 0
		}
		a.Role, err = a.Role.Weekly(a.Balance.Debt)
		if err != nil {
			return err
		}
		kind := "unchanged"
		switch {
		case a.Role.Desired && !before.Desired:
			kind = "new"
		case a.Role.Desired:
			kind = "continued"
		case before.Desired:
			kind = "escaped"
		}
		if err := recordWeeklyRole(tx, ref, race.Week, a, before, kind); err != nil {
			return err
		}
		a.LastSettlementWeek = race.Week
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		if err := saveFinanceReceipt(tx, ref, "weekly account settlement", award); err != nil {
			return err
		}
	}
	if err := recordWeeklyRole(tx, "weekly-snapshot:"+race.Week, race.Week, FinanceAccount{}, fgb.Role{}, "snapshot"); err != nil {
		return err
	}
	return saveFinanceReceipt(tx, key, "weekly settlement", summary)
}

func recordWeeklyRole(tx RacingFinanceTx, key, week string, a FinanceAccount, before fgb.Role, kind string) error {
	writer, ok := tx.(interface {
		SaveWeeklyRoleTransition(string, string, string, string, fgb.Role, fgb.Role) error
	})
	if !ok {
		return nil
	}
	// 週報のロール掲載は v2 で同意済み。ランキング移行で過去の同意範囲は変えない。
	if kind != "snapshot" && a.ConsentVersion != "2" && a.ConsentVersion != FGBConsentVersion {
		kind = "withheld"
	}
	return writer.SaveWeeklyRoleTransition(key, week, a.User, kind, before, a.Role)
}
