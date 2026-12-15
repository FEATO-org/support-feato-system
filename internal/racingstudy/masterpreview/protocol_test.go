package masterpreview

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/racing"
)

func reviewer() Access {
	return Access{Scope: Scope{"guild", "channel", "actor"}, ConfiguredGuild: "guild", AllowListed: true, Administrator: true}
}

func knownWeek() time.Time {
	return racing.WeekStart(time.Date(2027, 1, 4, 0, 0, 0, 0, time.UTC))
}

type receiptFixture struct {
	mu       sync.Mutex
	state    Boundary
	receipts []Receipt
}

var errCommitFixture = errors.New("injected commit failure")

// 明示依存のテスト用store。確定取引の途中に障害を注入し、コミット前/後を区別する。
func (f *receiptFixture) submit(r Review, a Confirmation, access Access, now time.Time, fail string) (Decision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var prior *Receipt
	for i := range f.receipts {
		if f.receipts[i].RequestID == a.RequestID || f.receipts[i].ReviewDigest == a.ReviewDigest {
			prior = &f.receipts[i]
			break
		}
	}
	d, err := Confirm(r, a, f.state, access, now, prior)
	if err != nil || d.Replay {
		return d, err
	}
	if fail == "before" {
		return Decision{}, errCommitFixture
	}
	if d.Receipt.Mode == Edit {
		f.state.Pending = d.Snapshot.Ref()
	} else {
		f.state.Current = d.Snapshot.Ref()
	}
	f.receipts = append(f.receipts, d.Receipt)
	if fail == "after" {
		return Decision{}, errCommitFixture
	}
	return d, nil
}

func TestPreviewAuthorityExpiryAndDurableRetry(t *testing.T) {
	now := knownWeek()
	c, err := BuildInitial(newInitial(Generate, 42, racing.V9MasterVersion, Patch{}))
	if err != nil {
		t.Fatal(err)
	}
	access := reviewer()
	f := &receiptFixture{}
	r, err := Preview(c, f.state, access, "初期候補", now)
	if err != nil || f.state != (Boundary{}) || len(f.receipts) != 0 {
		t.Fatalf("preview has side effects or failed: %v", err)
	}
	for _, mutate := range []func(*Access){
		func(a *Access) { a.Administrator = false }, func(a *Access) { a.AllowListed = false },
		func(a *Access) { a.ConfiguredGuild = "" }, func(a *Access) { a.ConfiguredGuild = "other" },
		func(a *Access) { a.Guild, a.ConfiguredGuild = "other", "other" },
		func(a *Access) { a.Channel = "elsewhere" }, func(a *Access) { a.Actor = "stranger" },
	} {
		noAccess := access
		mutate(&noAccess)
		if noAccess.Guild != noAccess.ConfiguredGuild || !noAccess.AllowListed || !noAccess.Administrator {
			if _, err := Preview(c, f.state, noAccess, "初期候補", now); !errors.Is(err, ErrAuthority) {
				t.Fatalf("unauthorized preview: %v", err)
			}
		}
		if _, err := f.submit(r, Confirmation{r.Digest(), "11"}, noAccess, now, ""); !errors.Is(err, ErrAuthority) {
			t.Fatalf("unauthorized confirmation: %v", err)
		}
	}
	if _, err := Preview(c, f.state, access, "", now); !errors.Is(err, ErrConfirmation) {
		t.Fatalf("missing audit reason accepted: %v", err)
	}
	if _, err := f.submit(r, Confirmation{RequestID: "11"}, access, now, ""); !errors.Is(err, ErrConfirmation) {
		t.Fatalf("missing explicit confirmation accepted: %v", err)
	}
	a := Confirmation{r.Digest(), "11"}
	if _, err := f.submit(r, a, access, r.ExpiresAt(), ""); !errors.Is(err, ErrStale) {
		t.Fatalf("expired confirmation accepted: %v", err)
	}
	otherReview, err := Preview(c, f.state, access, "独立した初期候補", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.submit(r, a, access, now, "before"); !errors.Is(err, errCommitFixture) ||
		len(f.receipts) != 0 || f.state != (Boundary{}) {
		t.Fatalf("failed transaction leaked a receipt or master: %v", err)
	}
	if _, err := f.submit(r, a, access, now, "after"); !errors.Is(err, errCommitFixture) ||
		len(f.receipts) != 1 || f.state.Current != c.Snapshot().Ref() {
		t.Fatalf("lost response fixture did not commit exactly one master: %v", err)
	}
	restarted := &receiptFixture{state: f.state, receipts: append([]Receipt(nil), f.receipts...)}
	d, err := restarted.submit(r, a, access, now.Add(time.Second), "")
	if err != nil || !d.Replay || d.Receipt != f.receipts[0] || d.Snapshot != (Snapshot{}) {
		t.Fatalf("retry performed another operation or lost its receipt: %v", err)
	}
	if _, err := restarted.submit(r, Confirmation{r.Digest(), "12"}, access, now, ""); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("second click with new request id accepted: %v", err)
	}
	if _, err := restarted.submit(otherReview, Confirmation{otherReview.Digest(), "11"}, access, now, ""); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("request ID was reused: %v", err)
	}
	if _, err := restarted.submit(otherReview, Confirmation{otherReview.Digest(), "13"}, access, now, ""); !errors.Is(err, ErrStale) {
		t.Fatalf("competing initialization did not see revision 1: %v", err)
	}
	access.Administrator = false
	if _, err := restarted.submit(r, a, access, now, ""); !errors.Is(err, ErrAuthority) {
		t.Fatalf("revoked role can replay stored receipt: %v", err)
	}
}

func TestFutureEditRequiresUnchangedWeekHistoryAndRevision(t *testing.T) {
	base, err := Legacy(generated(t, 42, racing.V9MasterVersion))
	if err != nil {
		t.Fatal(err)
	}
	c, err := BuildEdit(base, Patch{Horses: []HorsePatch{{ID: 1, Name: ptr("テストホース")}}})
	if err != nil || c.AffectsPerformance() || len(c.Changes()) != 1 {
		t.Fatalf("name-only edit not distinguished: %v", err)
	}
	other, err := BuildEdit(base, Patch{Horses: []HorsePatch{{ID: 2, Name: ptr("テストホース")}}})
	if err != nil {
		t.Fatal(err)
	}
	week := knownWeek()
	next := nextWeek(week)
	now := next.Add(-time.Minute)
	access := reviewer()
	initial := Boundary{Current: base.Ref(), LatestWeek: week, History: sha256.Sum256([]byte("actual-start-history"))}
	r, err := Preview(c, initial, access, "改名", now)
	if err != nil || !r.EffectiveAt().Equal(next) || !r.ExpiresAt().Equal(next) {
		t.Fatalf("preview not pinned to next unconfirmed week: %v", err)
	}
	second, err := Preview(other, initial, access, "別の改名", now)
	if err != nil {
		t.Fatal(err)
	}
	a := Confirmation{r.Digest(), "21"}
	for _, mutate := range []func(*Boundary){
		func(b *Boundary) { b.Current = other.Snapshot().Ref() },
		func(b *Boundary) { b.Pending = other.Snapshot().Ref() },
		func(b *Boundary) { b.LatestWeek = next },
		func(b *Boundary) { b.History = sha256.Sum256([]byte("adjusted history for same week")) },
	} {
		moved := initial
		mutate(&moved)
		if _, err := Confirm(r, a, moved, access, now, nil); !errors.Is(err, ErrStale) {
			t.Fatalf("stale target accepted: %v", err)
		}
	}
	if _, err := Preview(c, initial, access, "改名", next); !errors.Is(err, ErrStale) {
		t.Fatalf("week already started but preview accepted: %v", err)
	}
	f := &receiptFixture{state: initial}
	done := make(chan error, 2)
	for i, v := range []Review{r, second} {
		go func() {
			_, err := f.submit(v, Confirmation{v.Digest(), fmt.Sprint(i + 21)}, access, now, "")
			done <- err
		}()
	}
	var ok, stale int
	for range 2 {
		switch err := <-done; {
		case err == nil:
			ok++
		case errors.Is(err, ErrStale):
			stale++
		default:
			t.Fatal(err)
		}
	}
	if ok != 1 || stale != 1 || len(f.receipts) != 1 || f.state.Current != base.Ref() ||
		f.state.Pending != f.receipts[0].Candidate || !f.state.LatestWeek.Equal(week) {
		t.Fatal("reservation overwrote active master/current week or another pending edit")
	}
}

func TestBoundWeekAndFrozenRaceReplayUsePreviousIDs(t *testing.T) {
	m0 := generated(t, 42, racing.V9MasterVersion)
	base, err := Legacy(m0)
	if err != nil {
		t.Fatal(err)
	}
	week := knownWeek()
	old, err := racing.GenerateScheduleVersion(t.Context(), m0, week, 9401, nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := PinWeek(base, old, nil)
	if err != nil {
		t.Fatal(err)
	}
	horseID := old.Races[0].Entries[0].HorseID
	h := m0.Horses[horseID-1]
	total := 450
	if h.Division == 2 {
		total = 320
	}
	changed, err := BuildEdit(base, Patch{Horses: []HorsePatch{{
		ID: horseID, Name: ptr("テストホース"), Abilities: ptr([5]int{total / 5, total / 5, total / 5, total / 5, total / 5}),
	}}, Trainers: []TrainerPatch{{ID: h.TrainerID, Name: ptr("検証調教師")}}})
	if err != nil {
		t.Fatal(err)
	}
	next := changed.Snapshot()
	prior := replayInput(t, old, m0)
	r0, err := racing.RunRace(prior)
	if err != nil {
		t.Fatal(err)
	}
	o0, err := racing.CalculateOdds(prior)
	if err != nil {
		t.Fatal(err)
	}
	// 新しい版が先に見つかっても、週の参照を勝手に置き換えない。
	for _, find := range []func(Ref) (Snapshot, bool){
		func(_ Ref) (Snapshot, bool) { return Snapshot{}, false },
		func(_ Ref) (Snapshot, bool) { return next, true },
		func(_ Ref) (Snapshot, bool) { return Snapshot{ref: base.ref, json: next.json}, true },
	} {
		if _, _, err := pinned.Read(find); !errors.Is(err, ErrSnapshot) {
			t.Fatalf("missing/corrupt revision did not fail closed: %v", err)
		}
	}
	find := func(r Ref) (Snapshot, bool) {
		m := map[Ref]Snapshot{base.Ref(): base, next.Ref(): next}
		s, ok := m[r]
		return s, ok
	}
	stored, previousMaster, err := pinned.Read(find)
	if err != nil || !reflect.DeepEqual(previousMaster, m0) {
		t.Fatalf("reading pinned week fetched current master: %v", err)
	}
	rerun := replayInput(t, stored, previousMaster)
	r1, re := racing.RunRace(rerun)
	o1, oe := racing.CalculateOdds(rerun)
	if re != nil || oe != nil || !reflect.DeepEqual(r0, r1) || !reflect.DeepEqual(o0, o1) ||
		rerun.Entries[0].Horse.ID != horseID || rerun.Entries[0].Horse.Name != h.Name {
		t.Fatal("old name, IDs, result or price changed after edit")
	}
	m1 := snapshotMaster(t, next)
	future, err := racing.GenerateScheduleVersion(t.Context(), m1, nextWeek(week), 9402, []racing.Schedule{old}, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	pinnedFuture, err := PinWeek(next, future, []racing.Schedule{old})
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := pinnedFuture.Read(find)
	if err != nil || got.Horses[horseID-1].ID != horseID || got.Horses[horseID-1].Name != "テストホース" ||
		got.Trainers[h.TrainerID-1].ID != h.TrainerID || got.Trainers[h.TrainerID-1].Name != "検証調教師" {
		t.Fatalf("next week did not read new frozen data: %v", err)
	}
}

func replayInput(t *testing.T, s racing.Schedule, m racing.Master) racing.EngineInput {
	t.Helper()
	r := s.Races[0]
	in := racing.EngineInput{
		RaceID: s.Week.Format("2006-01-02") + "/01", Race: r, Seed: 1234,
		EngineVersion: racing.EngineVersion, ConfigVersion: racing.EngineConfigVersion2,
	}
	for _, c := range m.Courses {
		if c.ID == r.CourseID {
			in.Course = c
		}
	}
	for _, e := range r.Entries {
		h := m.Horses[e.HorseID-1]
		trainer := m.Trainers[h.TrainerID-1]
		c, err := racing.DrawSlotCondition(r.Start, nil, trainer.Traits, int64(h.ID))
		if err != nil {
			t.Fatal(err)
		}
		in.Entries = append(in.Entries, racing.EngineEntry{Horse: h, Trainer: trainer, Number: e.Number, Condition: c.Condition})
	}
	return in
}

func TestWeekConfirmationAndEditCannotCross(t *testing.T) {
	m := generated(t, 42, racing.V9MasterVersion)
	base, err := Legacy(m)
	if err != nil {
		t.Fatal(err)
	}
	edit, err := BuildEdit(base, Patch{Horses: []HorsePatch{{ID: 1, Name: ptr("テストホース")}}})
	if err != nil {
		t.Fatal(err)
	}
	week := knownWeek()
	old, err := racing.GenerateScheduleVersion(t.Context(), m, week, 123, nil, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	history := []racing.Schedule{old}
	digest, err := HistoryFingerprint(history)
	if err != nil {
		t.Fatal(err)
	}
	state := Boundary{Current: base.Ref(), LatestWeek: week, History: digest}
	next := nextWeek(week)
	now := next.Add(-10 * time.Minute)
	s, err := racing.GenerateScheduleVersion(t.Context(), m, next, 125, history, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	withoutEdit, err := PlanWeek(state, base, s, history)
	if err != nil {
		t.Fatal(err)
	}
	access := reviewer()
	review, err := Preview(edit, state, access, "次週の改名", now)
	if err != nil {
		t.Fatal(err)
	}
	a := Confirmation{review.Digest(), "331"}
	weekFirst, err := ConfirmWeek(withoutEdit, state)
	if err != nil || weekFirst.NextActive != base.Ref() || weekFirst.ConsumeEdit {
		t.Fatalf("unexpected normal confirmation: %v", err)
	}
	afterWeekFirst := state
	afterWeekFirst.LatestWeek = weekFirst.Week
	if _, err := Confirm(review, a, afterWeekFirst, access, now, nil); !errors.Is(err, ErrStale) {
		t.Fatalf("already confirmed program would be edited: %v", err)
	}

	f := &receiptFixture{state: state}
	reserved, err := f.submit(review, a, access, now, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ConfirmWeek(withoutEdit, f.state); !errors.Is(err, ErrStale) {
		t.Fatalf("old generator won after new reservation: %v", err)
	}
	if _, err := PlanWeek(f.state, base, s, history); !errors.Is(err, ErrStale) {
		t.Fatalf("pending snapshot silently substituted: %v", err)
	}
	newMaster := snapshotMaster(t, reserved.Snapshot)
	newSchedule, err := racing.GenerateScheduleVersion(t.Context(), newMaster, next, 125, history, racing.SlotScheduleVersion, nil)
	if err != nil {
		t.Fatal(err)
	}
	planned, err := PlanWeek(f.state, reserved.Snapshot, newSchedule, history)
	if err != nil {
		t.Fatal(err)
	}
	// 番組JSONだけでは元予定時刻の変化が見えない。編成用のdigestは検出する。
	history[0].Races[len(old.Races)-1].ScheduledStart = old.Races[len(old.Races)-1].Start
	drift, err := HistoryFingerprint(history)
	if err != nil || drift == digest {
		t.Fatal("missing planned start evidence in history digest")
	}
	staleHistory := f.state
	staleHistory.History = drift
	if _, err := ConfirmWeek(planned, staleHistory); !errors.Is(err, ErrStale) {
		t.Fatalf("actual-history change was missed: %v", err)
	}
	changeFirst, err := ConfirmWeek(planned, f.state)
	if err != nil || !changeFirst.ConsumeEdit || changeFirst.NextActive != reserved.Snapshot.Ref() ||
		changeFirst.Pin.master != reserved.Snapshot.Ref() || !changeFirst.Week.Equal(next) {
		t.Fatalf("week and reserved revision not atomically coupled: %v", err)
	}
	afterChangeFirst := Boundary{Current: changeFirst.NextActive, LatestWeek: changeFirst.Week, History: drift}
	if _, err := ConfirmWeek(planned, afterChangeFirst); !errors.Is(err, ErrStale) {
		t.Fatalf("same week could be committed twice: %v", err)
	}
}
