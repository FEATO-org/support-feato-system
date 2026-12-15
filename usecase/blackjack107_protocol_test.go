package usecase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/FEATO-org/support-feato-system/domain/fgb"
	"github.com/bwmarrin/discordgo"
)

// DBで試すのは受付→Stand/期限切れ→精算と請求の境界だけ。
// 1つ前の私有スナップショットと一意な次revisionを使う試験片。
// 本番で隠し札を汎用receiptに格納する設計ではない。
type bj107State struct {
	Book         bj107Book
	Cards        []byte
	Held, Expiry int64
	Round        string
	Payment      bj107Payment
	Claimed      int64
}

type bj107Request struct {
	Owner, ID, Action string
	Revision          int
	Stake             int64
}

var bj107Interrupted = errors.New("interrupted test transaction")

func bj107Apply(ctx context.Context, store RacingFinanceStore, q bj107Request, deck []byte, abort bool) (bj107State, error) {
	var next bj107State
	if q.Revision < 0 || q.Revision > 1000000 || !snowflake(q.Owner) || !snowflake(q.ID) {
		return next, bj107Invalid
	}
	err := store.Transact(ctx, func(tx RacingFinanceTx) error {
		key := "interaction:" + q.ID
		fp := fmt.Sprintf("BJ107-A:%s:%d:%s:%d", q.Owner, q.Revision, q.Action, q.Stake)
		if replay, err := financeReplay(tx, key, fp, &next); replay || err != nil {
			return err
		}
		version := func(i int) string { return fmt.Sprintf("lab107:%s:%d", q.Owner, i) }
		if _, err := tx.Receipt(version(q.Revision + 1)); err == nil {
			return ErrFinanceConflict
		} else if !errors.Is(err, ErrFinanceMissing) {
			return err
		}
		if q.Revision > 0 {
			saved, err := tx.Receipt(version(q.Revision))
			if err != nil {
				return err
			}
			if err = json.Unmarshal(saved.Response, &next); err != nil {
				return err
			}
		}
		if err := ensureFinanceWeekCurrent(tx); err != nil {
			return err
		}
		a, err := tx.Account(q.Owner)
		if err != nil {
			return err
		}
		now := tx.Now()
		var d fgb.Delta
		next.Payment, next.Claimed = bj107Payment{}, 0
		switch q.Action {
		case "open":
			permission, errPermission := racingPermission(tx)
			if errPermission != nil {
				return errPermission
			}
			if permission.Mode != RacingActive {
				return ErrFinanceState
			}
			if !a.Active(now) || a.ConsentVersion != FGBConsentVersion || next.Round != "" || len(deck) < 4 {
				return bj107Invalid
			}
			d, err = next.Book.reserve(a.Balance, 0, q.Stake, bj107Standard)
			next.Round, next.Cards, next.Held, next.Expiry = key, deck, q.Stake, now.Add(time.Minute).UnixMicro()
		case "stand", "expire":
			if next.Round == "" || (q.Action == "expire") != (now.UnixMicro() >= next.Expiry) || q.Stake != 0 {
				return bj107Invalid
			}
			r := bj107Fixed(next.Cards, next.Held, next.Held, bj107Standard, true)
			next.Book, next.Payment, err = next.Book.settle(bj107Week(now), 1000, next.Held, r)
			d = next.Payment.Delta
			next.Round, next.Cards, next.Held, next.Expiry = "", nil, 0, 0
		case "claim":
			if next.Round != "" || q.Stake != 0 {
				return bj107Invalid
			}
			next.Book, d, err = next.Book.claim()
			next.Claimed = d.Available
		default:
			return bj107Invalid
		}
		if err != nil {
			return err
		}
		if d != (fgb.Delta{}) {
			if err = writeFinanceLedger(tx, &a, "lab107", version(q.Revision+1), q.Action, "", d); err != nil {
				return err
			}
			if err = tx.SaveAccount(a); err != nil {
				return err
			}
		}
		if err = saveFinanceReceipt(tx, version(q.Revision+1), fp, next); err != nil {
			return err
		}
		if err = saveFinanceReceipt(tx, key, fp, next); err != nil {
			return err
		}
		if abort {
			return bj107Interrupted
		}
		return nil
	})
	if err != nil {
		return bj107State{}, err
	}
	return next, nil
}

// 通信はDB取引の外。本人確認と非公開応答の契約だけを模擬し、
// 入力データから私有スナップショットやカード列全体を転送しない。
type bj107FakeDiscord struct {
	ackFails, editFails bool
	reply               discordgo.WebhookEdit
	flags               discordgo.MessageFlags
}

func (d *bj107FakeDiscord) handle(i discordgo.Interaction, q bj107Request, run func() (bj107State, error)) error {
	if i.GuildID != "107" || i.Member == nil || i.Member.User == nil || i.Member.User.ID != q.Owner ||
		i.ID != q.ID || i.Member.User.Bot || q.Action == "expire" {
		return ErrParticipation
	}
	if d.ackFails {
		return bj107Interrupted
	}
	d.flags = discordgo.MessageFlagsEphemeral
	s, err := run()
	if err != nil {
		return err
	}
	if d.editFails {
		return bj107Interrupted
	}
	m := fmt.Sprintf("未払%d F$ / 週純利益%d F$ / 残り%d F$ / 消滅%d F$ / 払戻%d F$", s.Book.pending(), s.Book.Profit, bj107Room(1000, s.Book.Profit), s.Payment.Burn, s.Claimed+s.Payment.Delta.Available)
	if s.Round != "" {
		m += fmt.Sprintf(" / 手札%d・%d / 親%d・伏 / 拘束%d F$", s.Cards[0], s.Cards[2], s.Cards[1], s.Held)
	}
	if s.Book.Profit >= 1000 {
		m += " / 上限到達。現在の利益枠は0 F$です。"
	}
	d.reply = discordgo.WebhookEdit{Content: &m}
	return nil
}

func TestBlackjack107FakeDiscord(t *testing.T) {
	q := bj107Request{"110", "999", "open", 0, 10}
	i := discordgo.Interaction{GuildID: "107", ID: q.ID, Member: &discordgo.Member{User: &discordgo.User{ID: "220"}}}
	var calls int
	run := func() (bj107State, error) {
		calls++
		return bj107State{Book: bj107Book{Limit: 1000, Profit: 1000}, Round: "private", Cards: []byte{9, 10, 8, 13, 11}, Held: 10}, nil
	}
	var d bj107FakeDiscord
	if !errors.Is(d.handle(i, q, run), ErrParticipation) || calls != 0 {
		t.Fatal("foreign interaction")
	}
	i.Member.User.ID = q.Owner
	d.ackFails = true
	if !errors.Is(d.handle(i, q, run), bj107Interrupted) || calls != 0 {
		t.Fatal("finance after failed ack")
	}
	d.ackFails = false
	bj107Check(t, d.handle(i, q, run))
	body := *d.reply.Content
	if d.flags != discordgo.MessageFlagsEphemeral || calls != 1 || !strings.Contains(body, "親10・伏") ||
		!strings.Contains(body, "上限到達") || strings.Contains(body, "13") || strings.Contains(body, "private") {
		t.Fatal(body)
	}
}
