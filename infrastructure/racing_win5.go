package infrastructure

import (
	"database/sql"
	"encoding/json"
	"math"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
)

// 既定は空の採用登録。通常券の一括 enable、管理者設定、環境変数、再起動では変更しない。
func (t *racingFinanceTx) Win5Approval() (usecase.Win5Approval, error) {
	if t.win5Approval == nil {
		return usecase.Win5Approval{}, nil
	}
	g, err := sqlc.New(t.tx).Win5Guild(t.ctx)
	if err != nil {
		return usecase.Win5Approval{}, err
	}
	if g != t.win5Approval.GuildID {
		return usecase.Win5Approval{}, usecase.ErrFinanceState
	}
	return *t.win5Approval, nil
}

func (t *racingFinanceTx) Win5Event(week string) (usecase.Win5Event, error) {
	var e usecase.Win5Event
	q := sqlc.New(t.tx)
	r, err := q.Win5Event(t.ctx, usecase.Win5ID(week))
	if err != nil {
		return e, financeRowError(err)
	}
	var key string
	switch v := r.WeekKey.(type) {
	case []byte:
		key = string(v)
	case string:
		key = v
	}
	if week != key || json.Unmarshal([]byte(r.Contract), &e.Book) != nil ||
		r.CutoffUs != financeMicros(e.Book.Cutoff()) || r.FinalUs != financeMicros(e.Book.Legs[4].Start) ||
		r.ResultID.Valid != (r.ResultID.String != "") {
		return e, usecase.ErrFinanceInvariant
	}
	// [5] へのデコードは余分な脚を捨てるため、保存した正規形そのものも要求する。
	canonical, err := json.Marshal(e.Book)
	if err != nil || string(canonical) != r.Contract {
		return e, usecase.ErrFinanceInvariant
	}
	e.ID, e.GuildID, e.ContractSHA, e.State, e.ResultID = r.EventID, r.GuildID, r.ContractSha, r.EventState, r.ResultID.String
	e.Opened, e.SettledAt, e.NotifyDM = financeTime(r.OpenedUs), financeTime(r.SettledUs), r.NotifyDm
	legs, err := q.Win5Legs(t.ctx, r.EventID)
	if err != nil {
		return e, err
	}
	if len(legs) != 5 {
		return e, usecase.ErrFinanceInvariant
	}
	for i, l := range legs {
		if int(l.Ordinal) != i+1 || l.RaceID != e.Book.Legs[i].RaceID || l.EventID != e.ID {
			return e, usecase.ErrFinanceInvariant
		}
		e.Results[i] = usecase.Win5LegResult{ResultID: l.ResultID.String, SHA: l.ResultSha, WinnerID: int(l.WinnerID)}
	}
	return e, nil
}

func (t *racingFinanceTx) InsertWin5Event(e usecase.Win5Event) error {
	q := sqlc.New(t.tx)
	book, err := json.Marshal(e.Book)
	if err != nil {
		return err
	}
	err = q.Win5NewEvent(t.ctx, sqlc.Win5NewEventParams{EventID: e.ID, WeekKey: e.Book.Week, GuildID: e.GuildID,
		Contract: string(book), ContractSha: e.ContractSHA, OpenedUs: financeMicros(e.Opened), CutoffUs: financeMicros(e.Book.Cutoff()),
		FinalUs: financeMicros(e.Book.Legs[4].Start), NotifyDm: e.NotifyDM})
	if err != nil {
		return err
	}
	for i, l := range e.Book.Legs {
		if err = q.Win5NewLeg(t.ctx, sqlc.Win5NewLegParams{EventID: e.ID, Ordinal: int8(i + 1), RaceID: l.RaceID}); err != nil {
			return err
		}
	}
	return nil
}

func win5Changed(n int64, err error) error {
	if err == nil && n != 1 {
		return usecase.ErrFinanceConflict
	}
	return err
}

func win5ResultID(id string) sql.NullString { return sql.NullString{Valid: id != "", String: id} }

func (t *racingFinanceTx) AdvanceWin5(from, to usecase.Win5Event) error {
	q := sqlc.New(t.tx)
	for i, l := range to.Results {
		if from.Results[i] == l {
			continue
		}
		if l.ResultID == "" || l.WinnerID < 0 || l.WinnerID > math.MaxInt32 {
			return usecase.ErrFinanceInvariant
		}
		if err := win5Changed(q.Win5FinishLeg(t.ctx, sqlc.Win5FinishLegParams{EventID: from.ID, Ordinal: int8(i + 1),
			RaceID: from.Book.Legs[i].RaceID, ResultID: win5ResultID(l.ResultID), ResultSha: l.SHA, WinnerID: int32(l.WinnerID)})); err != nil {
			return err
		}
	}
	// Resolving から同じ状態に留まる間は脚だけ進める。更新行数ゼロを誤認しない。
	if from.State == to.State {
		return nil
	}
	return win5Changed(q.Win5Progress(t.ctx, sqlc.Win5ProgressParams{EventID: from.ID, EventState: to.State,
		PreviousState: from.State, ResultID: win5ResultID(to.ResultID), SettledUs: financeMicros(to.SettledAt)}))
}

func (t *racingFinanceTx) Win5Tickets(eventID, user string) ([]usecase.Win5Ticket, error) {
	rows, err := sqlc.New(t.tx).Win5Tickets(t.ctx, sqlc.Win5TicketsParams{EventID: eventID, OwnerID: user})
	if err != nil {
		return nil, err
	}
	tickets := make([]usecase.Win5Ticket, 0, len(rows))
	for _, r := range rows {
		var picks []racing.Win5Pick
		// 固定長配列への直接デコードは6脚目を捨ててしまうため件数を先に検査する。
		if json.Unmarshal([]byte(r.Selection), &picks) != nil || len(picks) != 5 ||
			r.Active.Valid != (r.TicketState == usecase.TicketOpen) || r.Active.Valid && r.Active.Int16 != 1 {
			return nil, usecase.ErrFinanceInvariant
		}
		tickets = append(tickets, usecase.Win5Ticket{ID: r.ID, PurchaseID: r.PurchaseID, EventID: r.EventID, User: r.DiscordID,
			Line: racing.Win5Line(picks), PriceVersion: r.PriceVersion, RuleVersion: r.RuleVersion, Stake: r.Stake,
			OddsTenths: int(r.OddsTenths), Status: r.TicketState, Payout: r.Payout, ResultID: r.ResultID.String, Created: financeTime(r.CreatedUs)})
	}
	return tickets, nil
}

func (t *racingFinanceTx) InsertWin5Ticket(v usecase.Win5Ticket) (int64, error) {
	line, err := json.Marshal(v.Line)
	if err != nil {
		return 0, err
	}
	return sqlc.New(t.tx).Win5NewTicket(t.ctx, sqlc.Win5NewTicketParams{PurchaseID: v.PurchaseID, EventID: v.EventID, DiscordID: v.User,
		Selection: string(line), PriceVersion: v.PriceVersion, RuleVersion: v.RuleVersion, OddsTenths: int32(v.OddsTenths),
		Stake: v.Stake, CreatedUs: financeMicros(v.Created)})
}

func (t *racingFinanceTx) FinishWin5Ticket(v usecase.Win5Ticket) error {
	return win5Changed(sqlc.New(t.tx).Win5FinishTicket(t.ctx, sqlc.Win5FinishTicketParams{ID: v.ID, EventID: v.EventID,
		TicketState: v.Status, ResultID: win5ResultID(v.ResultID), Payout: v.Payout}))
}

func (t *racingFinanceTx) CheckWin5Holds(user string) error {
	bad, err := sqlc.New(t.tx).Win5InvalidHolds(t.ctx, sqlc.Win5InvalidHoldsParams{OwnerID: user})
	if err == nil && bad {
		return usecase.ErrFinanceInvariant
	}
	return err
}

// 券1枚につき拘束1行、未精算以外は終端1行。数量・順序・本人・参照・時刻まで一致を要求。
func (t *racingFinanceTx) CheckWin5Journal(e usecase.Win5Event, tickets []usecase.Win5Ticket, user string) error {
	rows, err := sqlc.New(t.tx).Win5Journal(t.ctx, sqlc.Win5JournalParams{EventID: e.ID, OwnerID: user})
	if err != nil {
		return err
	}
	next := 0
	for _, v := range tickets {
		// 価格上限で同倍率になった他の5頭に差し替えられていても、発券時の受領証との照合で止める。
		original := v
		original.Status, original.ResultID, original.Payout = usecase.TicketOpen, "", 0
		raw, err := json.Marshal(original)
		if err != nil || next == len(rows) || rows[next].Response != string(raw) || rows[next].PurchasedUs != financeMicros(v.Created) {
			return usecase.ErrFinanceInvariant
		}
		match := func(kind, reason string, d fgb.Delta, at int64) bool {
			if next == len(rows) {
				return false
			}
			r := rows[next]
			next++
			return r.TicketID == v.ID && r.DiscordID == v.User && r.Kind == kind && r.Reason == reason &&
				r.AvailableDelta == d.Available && r.HeldDelta == d.Held && r.DebtDelta == d.Debt &&
				(r.CreatedUs == at || at == 0 && r.CreatedUs >= financeMicros(v.Created) && r.CreatedUs < financeMicros(e.Book.Cutoff()))
		}
		if !match("reserve", e.ID, fgb.Reserve(v.Stake), financeMicros(v.Created)) {
			return usecase.ErrFinanceInvariant
		}
		switch v.Status {
		case usecase.TicketOpen:
		case usecase.TicketReplaced, usecase.TicketCancelled:
			if !match("release", v.Status, fgb.Release(v.Stake), 0) {
				return usecase.ErrFinanceInvariant
			}
		default:
			kind := map[string]string{usecase.TicketWon: "payout", usecase.TicketLost: "loss", usecase.TicketRefunded: "refund"}[v.Status]
			if !match(kind, e.ResultID, fgb.Delta{Available: v.Payout, Held: -v.Stake}, financeMicros(e.SettledAt)) {
				return usecase.ErrFinanceInvariant
			}
		}
	}
	if next != len(rows) {
		return usecase.ErrFinanceInvariant
	}
	return nil
}

func (t *racingFinanceTx) Win5Latest(guild string) (string, error) {
	id, err := sqlc.New(t.tx).Win5Latest(t.ctx, guild)
	return id, financeRowError(err)
}

func (t *racingFinanceTx) Win5PublicLegs(id string) ([5]bool, error) {
	var out [5]bool
	rows, err := sqlc.New(t.tx).Win5PublicLegs(t.ctx, id)
	if err != nil {
		return out, err
	}
	for _, ordinal := range rows {
		if ordinal < 1 || ordinal > 5 {
			return out, usecase.ErrFinanceInvariant
		}
		out[ordinal-1] = true
	}
	return out, nil
}

func (t *racingFinanceTx) win5Walk(p usecase.RacingPeriod, all bool, visit func(string) error) error {
	from, to := financeMicros(p.From), financeMicros(p.To)
	if p.To.IsZero() {
		to = math.MaxInt64
	}
	ids, err := sqlc.New(t.tx).Win5Find(t.ctx, sqlc.Win5FindParams{FinalUs: from, FinalUs_2: to, IncludeOpen: all})
	if err != nil {
		return err
	}
	for _, id := range ids {
		week, err := usecase.Win5Week(id)
		if err != nil {
			return usecase.ErrFinanceInvariant
		}
		if err = visit(week); err != nil {
			return err
		}
	}
	return nil
}

// 通常券の競走別集計とは別ソース。FRAでは最終脚の予定時刻に1券として帰属させる。
func (t *racingFinanceTx) WalkWin5Tickets(p usecase.RacingPeriod, user string, visit func(usecase.Win5FinalTicket) error) error {
	return t.win5Walk(p, false, func(week string) error { return usecase.VisitWin5Final(t, week, user, visit) })
}
