package interfaces

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func racingTime(at time.Time) string {
	if at.IsZero() {
		return "—"
	}
	return at.In(usecase.RacingJST()).Format("01/02 15:04 JST")
}
func racingOdds(tenths int) string {
	if tenths < 10 {
		return "未確定"
	}
	return fmt.Sprintf("%d.%d", tenths/10, tenths%10)
}
func racingOddsLabel(tenths int, certified bool) string {
	multiplier := racingOdds(tenths) + "倍"
	switch {
	case tenths == 10:
		return multiplier + "（元返し・的中時は購入額と同額）"
	case tenths == 11 && certified:
		return multiplier + "（SFSプラス1・10 F$につき1 F$上乗せ）"
	default:
		return multiplier
	}
}

func racingRate(value *float64) string {
	if value == nil {
		return "N/A"
	}
	return fmt.Sprintf("%.2f%%", 100**value)
}
func racingState(state usecase.FinanceRaceState) string {
	switch state {
	case usecase.BettingOpen:
		return "発売中"
	case usecase.BettingClosed:
		return "締切済み"
	case usecase.Running:
		return "発走済み・結果未確定"
	case usecase.ResultConfirmed:
		return "結果確定・精算前"
	case usecase.Settled:
		return "精算済み"
	case usecase.Cancelled:
		return "中止・返還前"
	case usecase.Refunded:
		return "中止・返還済み"
	default:
		return "未発売"
	}
}
func racingGoing(going string) string {
	switch going {
	case "good":
		return "良"
	case "yielding":
		return "稍重"
	case "soft":
		return "重"
	case "heavy":
		return "不良"
	default:
		return "—"
	}
}
func racingSex(sex string) string {
	switch sex {
	case "male":
		return "牡"
	case "female":
		return "牝"
	case "gelding":
		return "せん"
	default:
		return "—"
	}
}

func racingCardTitle(c usecase.PublicRacingCard) string {
	if strings.TrimSpace(c.Name) == "" {
		c.Name = c.Course + " " + c.ID
	}
	state := racingState(c.State)
	if c.PreActivationSkip {
		state = "開始前のため未開催"
	}
	return fmt.Sprintf("**%s**  `%s`\n%s｜DIV.%d %s｜%s %dm｜%s｜%d頭｜%s",
		c.Name, c.ID, racingTime(c.Scheduled), c.Division, c.Grade, c.Course, c.Distance, racingGoing(c.Going), len(c.Entries), state)
}
func racingCard(c usecase.PublicRacingCard) string {
	lines := []string{racingCardTitle(c)}
	if c.Cancelled {
		return lines[0]
	}
	lines = append(lines, "締切 "+racingTime(c.Cutoff))
	entries := append([]usecase.PublicFinanceEntry(nil), c.Entries...)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Number < entries[j].Number })
	for _, e := range entries {
		line := fmt.Sprintf("%d. %s（ID %d、%s、D%d）｜%s（調教師ID %d）", e.Number, e.Name, e.HorseID, racingSex(e.Sex), e.Division, e.Trainer, e.TrainerID)
		if e.OddsTenths > 0 {
			line += fmt.Sprintf("｜%s｜%s｜%s", e.Rank, racingOddsLabel(e.OddsTenths, c.Standard != nil && c.Standard.Limit > 0), e.Comment)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
func racingResult(c usecase.PublicRacingCard) string {
	heading := racingCardTitle(c)
	if c.Cancelled {
		return heading
	}
	if c.Result == nil {
		return heading + "\n着順は未確定です。"
	}
	names := map[int]string{}
	for _, entry := range c.Entries {
		names[entry.HorseID] = entry.Name
	}
	lines := []string{heading}
	for _, f := range c.Result.Finish {
		gap := f.GapDisplay
		if gap == "" {
			gap = "—"
		}
		name := names[f.HorseID]
		if name == "" {
			name = fmt.Sprintf("馬ID %d", f.HorseID)
		}
		lines = append(lines, fmt.Sprintf("%d着　%d番 %s　%s", f.Rank, f.Number, name, gap))
	}
	return strings.Join(lines, "\n")
}

func racingPages[T any](items []T, page int) ([]T, string) {
	if len(items) == 0 {
		return nil, "該当する記録はありません。"
	}
	n := (len(items) + usecase.RacingPageSize - 1) / usecase.RacingPageSize
	page = max(1, page)
	if page > n {
		return nil, fmt.Sprintf("このページには記録がありません（全%dページ）。", n)
	}
	start := (page - 1) * usecase.RacingPageSize
	return items[start:min(start+usecase.RacingPageSize, len(items))], fmt.Sprintf("%d / %d ページ", page, n)
}

func racingProfileText(p usecase.RacingProfile, trainer bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**（ID %d）\n", p.Name, p.ID)
	unit := "出走"
	if trainer {
		fmt.Fprintf(&b, "所属馬 %s\n", strings.Join(p.Horses, "、"))
		unit = "所属馬の延べ出走"
	} else {
		fmt.Fprintf(&b, "%s・D%d・調教師 %s\n", racingSex(p.Sex), p.Division, p.Trainer)
	}
	writeStat := func(label string, m usecase.RacingPerformance) {
		rate := "N/A"
		if m.Starts != 0 {
			v := m.WinRate()
			rate = racingRate(&v)
		}
		fmt.Fprintf(&b, "%s　%d勝 / %d%s（%s）", label, m.Wins, m.Starts, unit, rate)
		if m.Generated > 0 {
			fmt.Fprintf(&b, "｜うち生成履歴%d走", m.Generated)
		}
		grades := make([]string, 0, len(m.Grades))
		for g := range m.Grades {
			grades = append(grades, g)
		}
		sort.Strings(grades)
		for _, g := range grades {
			fmt.Fprintf(&b, "｜%s %d勝", g, m.Grades[g])
		}
		b.WriteByte('\n')
	}
	writeStat("通算", p.Total)
	writeStat("当週を含む直近4週", p.FourWeeks)
	if len(p.Recent) == 0 {
		return b.String() + "成立した出走はありません。"
	}
	b.WriteString("直近5走\n")
	for _, st := range p.Recent {
		fmt.Fprintf(&b, "%s %s %s｜%d着/%d頭 %s\n", racingTime(st.Start), st.RaceID, st.Horse, st.Rank, st.Field, st.Gap)
	}
	return b.String()
}

var racingTicketStatuses = map[string]string{"open": "拘束中", "lost": "失券", "won": "的中", "cancelled": "取消", "replaced": "改券前", "refunded": "中止返還"}

func (s *RacingDiscord) renderPrivatePage(ctx context.Context, action string, actor racingActor, before int64) (string, []discordgo.MessageComponent, error) {
	var b strings.Builder
	var next int64
	switch action {
	case "tickets":
		p, err := s.reader.Tickets(ctx, actor.User, before)
		if err != nil {
			return "", nil, err
		}
		b.WriteString("**本人の馬券**\n")
		if len(p.Rows) == 0 {
			b.WriteString("馬券はありません。")
		}
		for _, t := range p.Rows {
			fmt.Fprintf(&b, "券%d｜%s｜%s %s｜%d F$・%s｜%s｜払戻・返還 %d F$\n",
				t.ID, t.RaceID, standardName(t.Kind), t.Horse, t.Stake, racingOddsLabel(t.OddsTenths, t.RuleVersion == "2"), racingTicketStatuses[t.Status], t.Payout)
		}
		next = p.Next
	case "history":
		p, err := s.reader.Ledger(ctx, actor.User, before)
		if err != nil {
			return "", nil, err
		}
		b.WriteString("**本人のFGB台帳**（F$）\n")
		if len(p.Rows) == 0 {
			b.WriteString("履歴はありません。")
		}
		for _, l := range p.Rows {
			label := ledgerDisplay(l.Kind)
			if a := l.Bonus; a != nil {
				label += fmt.Sprintf("（%s週・第%d段階）", a.Week, a.Tier)
			}
			fmt.Fprintf(&b, "%s %s｜利用可能 %+d・拘束 %+d・債務 %+d\n",
				racingTime(l.At), label, l.Delta.Available, l.Delta.Held, l.Delta.Debt)
		}
		next = p.Next
	default:
		return "", nil, usecase.ErrFinanceState
	}
	if next == 0 {
		return b.String(), nil, nil
	}
	buttons, err := s.prompt(s.now(), racingPrompt{actor: actor, action: action, cursor: next}, "続き")
	return b.String(), buttons, err
}

func ledgerDisplay(kind string) string {
	names := map[string]string{usecase.WeeklyBonusKind: "週間報奨金", "grant": "初回付与", "join": "参加", "leave": "離脱", "loan": "融資", "reserve": "購入拘束",
		"release": "取消・改券解除", "loss": "失券", "payout": "的中払戻", "refund": "中止返還", "repayment": "週次返済", "correction": "訂正"}
	if n := names[kind]; n != "" {
		return n
	}
	return "その他"
}

func (s *RacingDiscord) handleCommand(ctx context.Context, call racingInvocation, actor racingActor) (string, []discordgo.MessageComponent, error) {
	switch call.root + "/" + call.name {
	case "race/next":
		c, err := s.reader.Next(ctx)
		if err != nil {
			return "", nil, err
		}
		if !validRacingPublicRace(c.ID) {
			return racingCard(c), nil, nil
		}
		return racingCard(c), []discordgo.MessageComponent{discordgo.ActionsRow{Components: []discordgo.MessageComponent{racingCourseButton(c.ID)}}}, nil
	case "race/course":
		option, supplied := call.options["name"]
		if !supplied {
			return s.courseList(ctx, actor, "")
		}
		if option == nil || option.Type != discordgo.ApplicationCommandOptionString {
			return "", nil, usecase.ErrFinanceState
		}
		value, ok := option.Value.(string)
		if !ok {
			return "", nil, usecase.ErrFinanceState
		}
		id, err := strconv.Atoi(value)
		if err != nil || strconv.Itoa(id) != value {
			return "", nil, usecase.ErrFinanceState
		}
		return s.showCourse(ctx, actor, id, "")
	case "race/schedule":
		week := call.text("week")
		var rows []usecase.PublicRacingCard
		var err error
		if week == "" {
			rows, err = s.reader.Schedule(ctx)
		} else if reader, ok := s.reader.(interface {
			ScheduleFor(context.Context, string) ([]usecase.PublicRacingCard, error)
		}); ok {
			rows, err = reader.ScheduleFor(ctx, week)
		} else {
			err = usecase.ErrFinanceState
		}
		if err != nil {
			return "", nil, err
		}
		items, heading := racingPages(rows, call.integer("page"))
		title := "今週の番組"
		if week != "" {
			title = week + " 週の番組"
		}
		lines := []string{"**" + title + "** " + heading}
		for _, c := range items {
			lines = append(lines, racingCardTitle(c))
		}
		buttons, err := s.racingPageButtons(actor, "schedule", week, call.integer("page"), len(rows))
		return strings.Join(lines, "\n"), buttons, err
	case "race/result":
		c, err := s.reader.Card(ctx, call.text("race-id"))
		if err != nil {
			return "", nil, err
		}
		return s.racingResultPage(c, actor, 1)
	case "race/horse":
		period := call.text("period")
		if period == "" {
			period = horseAll
		}
		return s.showHorse(ctx, racingPrompt{actor: actor, action: horseSummary,
			horse: call.integer("id"), race: call.text("race-id"), alias: period})
	case "race/trainer":
		p, err := s.reader.Profile(ctx, call.integer("id"), true)
		return racingProfileText(p, true), nil, err
	case "race/ranking":
		kind := call.text("kind")
		if kind != "horse" && kind != "trainer" {
			return "", nil, usecase.ErrFinanceState
		}
		ranks, err := s.reader.RacingRanking(ctx, kind == "trainer")
		if err != nil {
			return "", nil, err
		}
		items, heading := racingPages(ranks, call.integer("page"))
		lines := []string{"**通算勝率**（最低5出走、調教師は所属馬の延べ出走） " + heading}
		for _, r := range items {
			line := fmt.Sprintf("%d位　%s｜%d/%d勝（%.2f%%）", r.Rank, r.Name, r.Wins, r.Starts, 100*float64(r.Wins)/float64(r.Starts))
			if r.Generated > 0 {
				line += fmt.Sprintf("｜うち生成履歴%d走", r.Generated)
			}
			lines = append(lines, line)
		}
		buttons, err := s.racingPageButtons(actor, "race-ranking", kind, call.integer("page"), len(ranks))
		return strings.Join(lines, "\n"), buttons, err
	case "race/bet":
		action := call.text("action")
		if action == "" {
			return s.startStandardPurchase(ctx, actor, "")
		}
		preview, err := s.reader.BetPreview(ctx, actor.User, action, call.integer("number"), int64(call.integer("stake")))
		if err != nil {
			return "", nil, err
		}
		message := fmt.Sprintf("**単勝券の確認**\n`%s`｜%d番 %s｜%d F$｜%s\n的中時の払戻見込 %d F$（元本込み）｜締切 %s",
			preview.Card.ID, preview.Entry.Number, preview.Entry.Name, preview.Stake, racingOddsLabel(preview.Entry.OddsTenths, preview.Card.Standard != nil && preview.Card.Standard.Limit > 0), preview.Payout, racingTime(preview.Card.Cutoff))
		if action == "cancel" {
			message += fmt.Sprintf("\n取消で拘束済みの%d F$が返還されます。", preview.Stake)
		}
		buttons, err := s.prompt(s.now(), racingPrompt{actor: actor, action: action, race: preview.Card.ID, horse: preview.Entry.HorseID, odds: preview.Entry.OddsTenths, amount: preview.Stake, ticket: preview.TicketID}, "確認して実行")
		return message, buttons, err
	case "race/tickets":
		if race := call.text("race-id"); race != "" {
			return s.standardManagement(ctx, actor, race, 1)
		}
		return s.renderPrivatePage(ctx, call.name, actor, 0)
	case "fgb/history":
		return s.renderPrivatePage(ctx, call.name, actor, 0)
	case "fgb/join":
		buttons, err := s.prompt(s.now(), racingPrompt{actor: actor, action: "join"}, "同意して参加")
		return "**FGB試験運用・参加同意 v" + usecase.FGBConsentVersion + "**\nF$は購入・換金・譲渡できないゲーム内通貨です。初回のみ1000 F$。活動中は毎日00:00 JSTに保有100 F$まで自動融資され、日曜最終競走後に利用可能残高から返済します。債務は繰り越します。週次返済後も債務がある場合、権限のない負け犬ロールが付きます。離脱後も債務・記録が残り、既発券は精算されます。負け犬の名前・状態・連続週数は週間報告に公開されます。馬券・残高・債務は本人へ表示します。公開ランキングは別途の明示同意が必要です。\n競走別収支の公開が有効な場合、適用後の競走では精算後に表示名・純収支・購入者数・総購入枚数を掲載します。複数券対応の競走では事前告知後に各購入者の確定購入枚数も掲載します。本人への精算DMは /race notifications で選択できます。" +
			"\n週間報奨金の適用週は、活動中の口座に成立馬券の週純利益1,000 F$以上で500 F$、5,000 F$以上で計1,500 F$を返済前に付与します。段階の合算や翌週への繰越はありません。", buttons, err
	case "fgb/leave":
		buttons, err := s.prompt(s.now(), racingPrompt{actor: actor, action: "leave"}, "離脱する")
		return "離脱すると日次・週次の対象から外れます。既発券は精算され、残高・債務・過去の記録は残ります。負け犬ロールの希望状態は解除されます。", buttons, err
	case "fgb/balance":
		a, err := s.reader.Account(ctx, actor.User)
		if err != nil {
			return "", nil, err
		}
		b, r := a.Balance, a.Role
		consentNotice := ""
		if a.Joined && a.ConsentVersion != usecase.FGBConsentVersion {
			consentNotice = "\n週間報告の公開項目が変わりました。/fgb join で内容を確認し、同意を更新できます。"
		}
		status := "参加中"
		if !a.Joined {
			status = "離脱中"
		} else if !a.Active(s.now()) {
			status = "休眠"
		}
		return fmt.Sprintf("**FGB口座｜%s**\n利用可能 %d F$｜拘束 %d F$｜債務 %d F$｜純資産 %d F$\n負け犬　連続 %d週・最長 %d週・累計 %d週・付与 %d回・脱却 %d回",
			status, b.Available, b.Held, b.Debt, b.NetWorth(), r.Consecutive, r.Maximum, r.Total, r.Granted, r.Escaped) + consentNotice, nil, nil
	case "fgb/ranking":
		action, alias := call.text("action"), call.text("alias")
		if action == "opt-in" || action == "opt-out" {
			notice := "ランキングの公開同意を撤回します。過去の投稿を閲覧者が保存している場合があります。"
			if action == "opt-out" {
				alias = ""
			} else {
				if !usecase.RacingRankingAlias(alias) {
					return "表示名は2〜24文字の文字・数字・ハイフン・下線で指定してください。", nil, nil
				}
				notice = fmt.Sprintf("「%s」の名前で通算純資産と、成立馬券5枚以上の通算ROI・件数を公開します。同意はいつでも撤回できます。", alias)
			}
			buttons, err := s.prompt(s.now(), racingPrompt{actor: actor, action: "ranking", alias: alias}, "確認")
			return notice, buttons, err
		}
		if action != "net" && action != "roi" {
			return "", nil, usecase.ErrFinanceState
		}
		roi := action == "roi"
		ranks, err := s.reader.FGRanking(ctx, roi)
		if err != nil {
			return "", nil, err
		}
		items, heading := racingPages(ranks, call.integer("page"))
		title := "現在の純資産"
		if roi {
			title = "通算ROI（成立馬券5枚以上）"
		}
		lines := []string{"**公開同意者ランキング｜" + title + "** " + heading}
		for _, r := range items {
			value := fmt.Sprintf("%d F$", r.NetWorth)
			if roi {
				value = fmt.Sprintf("%s（%d件）", racingRate(r.AccountROI), r.Starts)
			}
			lines = append(lines, fmt.Sprintf("%d位　%s｜%s", r.Rank, r.Name, value))
		}
		buttons, err := s.racingPageButtons(actor, "fgb-ranking", action, call.integer("page"), len(ranks))
		return strings.Join(lines, "\n"), buttons, err
	case "fgb/report":
		scope := call.text("scope")
		if scope != "public" && scope != "self" {
			return "", nil, usecase.ErrFinanceState
		}
		user := ""
		if scope == "self" {
			user = actor.User
		}
		w, err := s.reader.Weekly(ctx, user)
		if err != nil {
			return "", nil, err
		}
		text := fmt.Sprintf("**FGB先週報告（JST %s〜%s前）**\n成立・精算済み %d競走｜精算待ち %d",
			w.Period.From.Format("01/02"), w.Period.To.Format("01/02"), w.Completed, w.AwaitingSettlement)
		t := w.PublicFinance
		if user != "" {
			t = w.OwnFinance
		}
		if t != nil {
			text += fmt.Sprintf("\n購入 %d件｜賭金 %d F$｜払戻 %d F$｜ROI %s", t.Bets, t.Stake, t.Payout, racingRate(t.ROI))
		}
		if user == "" && t != nil {
			text += weeklyBonusText(w.PublicBonus)
		}
		if user != "" && w.OwnBonus != nil {
			a := w.OwnBonus
			tier := "該当なし"
			if a.Tier != 0 {
				tier = fmt.Sprintf("第%d段階", a.Tier)
			}
			text += fmt.Sprintf("\n%s週の週間報奨金｜馬券純利益 %+d F$｜%s・%d F$（返済前）", a.Week, a.Profit, tier, a.Amount)
		}
		if user != "" && w.OwnBank != nil {
			d := w.OwnBank
			text += fmt.Sprintf("\n本人の金銭変動 F$｜純資産 %s、馬券損益 %s、融資 %s、返済 %s、初回付与 %s、訂正 %s",
				d.NetChange.String(), d.Betting.String(), d.Loan.String(), d.Repayment.String(), d.Initial.String(), d.Correction.String())
			if w.OwnBonus != nil || d.Bonus.Sign() != 0 {
				text += fmt.Sprintf("、報奨金 %s（変動は記帳日基準）", d.Bonus.String())
			}
		}
		if t == nil {
			text += "\n公開できる購入集計はありません（購入者5人以上の場合に表示）。"
		}
		return text, nil, nil
	default:
		return "", nil, usecase.ErrFinanceState
	}
}
