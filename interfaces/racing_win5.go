package interfaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type win5Reader interface {
	Win5(context.Context, string, string, string) (usecase.Win5View, error)
	PreviewWin5(context.Context, usecase.Win5Order) (usecase.Win5Order, error)
}

const win5ControlPrefix = racingPromptPrefix + "w5:"

// 既存のDB確認tokenを再利用。custom_idにはランダムなキーだけを載せ、
// 本人・Guild・チャンネル・段階・旧券・順序付き選択・価格をサーバー側で保存する。
func (s *RacingDiscord) win5Token(actor racingActor, action string, step int, o usecase.Win5Order) (string, error) {
	data, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	id, err := s.flowToken(racingPrompt{actor: actor, action: "win5:" + action, cursor: int64(step), alias: string(data)})
	if err != nil {
		return "", err
	}
	return win5ControlPrefix + strings.TrimPrefix(id, racingPromptPrefix), nil
}

func win5Choice(leg usecase.Win5Card, id int) string {
	for _, e := range leg.Entries {
		if e.HorseID == id {
			return fmt.Sprintf("%d番 %s", e.Number, e.Name)
		}
	}
	return "—"
}

func renderWin5(v usecase.Win5View) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**WIN5｜%s週**　締切 %s\n", v.Week, racingTime(v.Cutoff))
	if v.State == usecase.Win5Open {
		fmt.Fprintf(&b, "5戦すべての勝馬を順に選択。1人1点・10〜%d F$（10刻み）。1戦でも中止なら全額返還。\n", v.Limit)
	} else if !v.Final {
		b.WriteString("受付終了。確定・公開済みの結果だけを表示します。\n")
	}
	for i, l := range v.Legs {
		fmt.Fprintf(&b, "%d. %s %s %dm %s", i+1, racingTime(l.Start), l.Course, l.Distance, l.Name)
		if v.Ticket.ID != 0 {
			fmt.Fprintf(&b, "｜選択 %s", win5Choice(l, v.Ticket.Line[i].HorseID))
		}
		if l.Refunded {
			b.WriteString("｜中止")
		} else if l.WinnerID != 0 {
			fmt.Fprintf(&b, "｜勝馬 %s", win5Choice(l, l.WinnerID))
		}
		b.WriteString("\n")
	}
	if t := v.Ticket; t.ID != 0 {
		fmt.Fprintf(&b, "本人券 #%d｜%d F$・%s倍｜%s", t.ID, t.Stake, racingOdds(t.OddsTenths), racingTicketStatuses[t.Status])
		if v.Final {
			fmt.Fprintf(&b, "｜払戻・返還 %d F$｜収支 %+d F$", t.Payout, t.Payout-t.Stake)
		}
	} else if v.Paused {
		b.WriteString("新しい購入・変更は現在受け付けていません。")
	} else if !v.CanBuy && v.State == usecase.Win5Open {
		b.WriteString("購入には /fgb join で参加・同意してください。")
	} else {
		b.WriteString("この開催の本人券はありません。")
	}
	return b.String()
}

func (s *RacingDiscord) showWin5(ctx context.Context, actor racingActor, week string) (string, []discordgo.MessageComponent, error) {
	reader, ok := s.reader.(win5Reader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	id := ""
	if week != "" {
		id = usecase.Win5ID(week)
	}
	v, err := reader.Win5(ctx, actor.Guild, actor.User, id)
	if errors.Is(err, usecase.ErrFinanceMissing) {
		return "参照できるWIN5開催はありません。通常馬券は /race bet から確認できます。", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	o := usecase.Win5Order{GuildID: actor.Guild, User: actor.User, EventID: v.ID, ExpectedTicketID: v.Ticket.ID,
		PriceVersion: v.PriceVersion, RuleVersion: v.RuleVersion, ContractSHA: v.ContractSHA}
	var buttons []discordgo.MessageComponent
	if v.CanBuy {
		label := "5頭を選ぶ"
		if v.Ticket.ID != 0 {
			label = "選び直して変更"
		}
		key, err := s.win5Token(actor, "start", 0, o)
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{CustomID: key, Label: label, Style: discordgo.PrimaryButton})
	}
	if v.CanCancel {
		o.Cancel = true
		key, err := s.win5Token(actor, "cancel", 0, o)
		if err != nil {
			return "", nil, err
		}
		buttons = append(buttons, discordgo.Button{CustomID: key, Label: "この券の取消", Style: discordgo.SecondaryButton})
	}
	if len(buttons) == 0 {
		return renderWin5(v), nil, nil
	}
	return renderWin5(v), []discordgo.MessageComponent{discordgo.ActionsRow{Components: buttons}}, nil
}

func (s *RacingDiscord) win5Prompt(ctx context.Context, p racingPrompt, req, value string) (string, []discordgo.MessageComponent, error) {
	var o usecase.Win5Order
	if json.Unmarshal([]byte(p.alias), &o) != nil || o.User != p.actor.User || o.GuildID != p.actor.Guild || p.cursor < 0 || p.cursor > 5 {
		return "", nil, errRacingPrompt
	}
	if p.action == "win5:confirm" {
		writer, ok := s.finance.(interface {
			WriteWin5(context.Context, usecase.Win5Order, string) (usecase.Win5Receipt, error)
		})
		if !ok || value != "" {
			return "", nil, errRacingPrompt
		}
		receipt, err := writer.WriteWin5(ctx, o, req)
		if err != nil {
			return "", nil, err
		}
		t := receipt.Ticket
		verb := "購入しました"
		if o.Cancel {
			verb = "取り消し、拘束を解除しました"
		} else if o.ExpectedTicketID != 0 {
			verb = "変更しました"
		}
		return fmt.Sprintf("WIN5 %s｜券 #%d を%s。%d F$・%s倍。\n/race win5 で選択と進捗を確認できます。", t.EventID, t.ID, verb, t.Stake, racingOdds(t.OddsTenths)), nil, nil
	}
	reader, ok := s.reader.(win5Reader)
	if !ok {
		return "", nil, usecase.ErrFinanceState
	}
	v, err := reader.Win5(ctx, p.actor.Guild, p.actor.User, o.EventID)
	if err != nil {
		return "", nil, err
	}
	if v.ID != o.EventID || v.ContractSHA != o.ContractSHA || v.Ticket.ID != o.ExpectedTicketID || v.State != usecase.Win5Open ||
		o.Cancel && !v.CanCancel || !o.Cancel && !v.CanBuy {
		return "", nil, errRacingPrompt
	}
	step := int(p.cursor)
	switch p.action {
	case "win5:start", "win5:cancel":
		if step != 0 || value != "" || (p.action == "win5:cancel") != o.Cancel {
			return "", nil, errRacingPrompt
		}
	case "win5:pick":
		if o.Cancel || step >= 5 {
			return "", nil, errRacingPrompt
		}
		l := v.Legs[step]
		for _, e := range l.Entries {
			if strconv.Itoa(e.Number) == value {
				o.Line[step] = racing.Win5Pick{RaceID: l.RaceID, HorseID: e.HorseID}
				break
			}
		}
		if o.Line[step].HorseID == 0 {
			return "", nil, errRacingPrompt
		}
		step++
	case "win5:stake":
		amount, err := strconv.ParseInt(value, 10, 64)
		if o.Cancel || step != 5 || err != nil || amount < 10 || amount > v.Limit || amount%10 != 0 {
			return "", nil, errRacingPrompt
		}
		o.Stake = amount
	default:
		return "", nil, errRacingPrompt
	}
	if o.Cancel || o.Stake != 0 {
		quote, err := reader.PreviewWin5(ctx, o)
		if err != nil {
			return "", nil, err
		}
		id, err := s.win5Token(p.actor, "confirm", 5, quote)
		if err != nil {
			return "", nil, err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "**WIN5 %s週｜内容確認**\n締切 %s\n", v.Week, racingTime(v.Cutoff))
		for i, l := range v.Legs {
			fmt.Fprintf(&b, "%s %s｜%s\n", l.RaceID, racingTime(l.Start), win5Choice(l, quote.Line[i].HorseID))
		}
		label := "この内容で購入"
		if quote.Cancel {
			label = "取消を確定"
			fmt.Fprintf(&b, "券 #%d の %d F$ を全額、拘束から戻します。", quote.ExpectedTicketID, quote.Stake)
		} else {
			if quote.ExpectedTicketID > 0 {
				label = "この内容で変更"
				fmt.Fprintf(&b, "券 #%d（%d F$）を置き換えます。\n", quote.ExpectedTicketID, v.Ticket.Stake)
			}
			fmt.Fprintf(&b, "%d F$・WIN5専用固定 %s倍。全的中時 %d F$（元本込み）。\n締切後の変更・取消はできません。", quote.Stake, racingOdds(quote.OddsTenths), quote.Gross)
		}
		return b.String(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.Button{Label: label, CustomID: id, Style: discordgo.PrimaryButton}}}}, nil
	}
	var options []discordgo.SelectMenuOption
	var body strings.Builder
	action, placeholder := "pick", "馬番を選択"
	if step == 5 {
		action, placeholder = "stake", "購入額を選択"
		for i, l := range v.Legs {
			fmt.Fprintf(&body, "%d. %s\n", i+1, win5Choice(l, o.Line[i].HorseID))
		}
		body.WriteString("購入額を選んでください。次に固定倍率と払戻見込を確認できます。")
		for n := int64(10); n <= v.Limit; n += 10 {
			options = append(options, discordgo.SelectMenuOption{Label: fmt.Sprintf("%d F$", n), Value: strconv.FormatInt(n, 10)})
		}
	} else {
		l := v.Legs[step]
		fmt.Fprintf(&body, "**WIN5 %d/5｜%s %s %dm %s**\n", step+1, racingTime(l.Start), l.Course, l.Distance, l.Name)
		for _, e := range l.Entries {
			options = append(options, discordgo.SelectMenuOption{Label: limitRacingOption(fmt.Sprintf("%d番 %s", e.Number, e.Name)), Value: strconv.Itoa(e.Number)})
			fmt.Fprintf(&body, "%d番 %s｜馬ID %d・調教師ID %d\n", e.Number, e.Name, e.HorseID, e.TrainerID)
		}
		body.WriteString("戦績は /race horse、調教師は /race trainer でIDを指定。通常発売前の調子・オッズは未確定です。")
	}
	key, err := s.win5Token(p.actor, action, step, o)
	if err != nil {
		return "", nil, err
	}
	return body.String(), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{discordgo.SelectMenu{
		CustomID: key, Placeholder: placeholder, MaxValues: 1, Options: options}}}}, nil
}
