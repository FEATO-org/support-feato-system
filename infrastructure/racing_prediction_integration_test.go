package infrastructure

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"github.com/go-sql-driver/mysql"
)

// 生成履歴の追加と通常開催を交互に進め、各発売時点で開いた新聞をあとから操作する。
// 直近4週は当週を含むため、4週前のAは通算のみ、3週前のBは両方に入る。
func TestRacingPredictionMariaDB(t *testing.T) {
	dsn := os.Getenv("SFS_RACING_PREDICTION_TEST_DSN")
	if dsn == "" {
		t.Skip("set SFS_RACING_PREDICTION_TEST_DSN to an empty local prediction schema")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil || cfg.DBName != "sfs_racing_p5_prediction" {
		t.Fatal("requires an empty local sfs_racing_p5_prediction schema")
	}
	x := newOwnerDB(t, "PREDICTION") // 接続前に共通のループバック制限も通す。
	x.wantCount(0, "SELECT (SELECT COUNT(*) FROM racing_backfill_batches)+(SELECT COUNT(*) FROM racing_discord_prompts)+(SELECT COUNT(*) FROM racing_owners)")
	bin := filepath.Join(t.TempDir(), "racing")
	build := exec.CommandContext(x.ctx, "go", "build", "-mod=readonly", "-o", bin, "../cmd/racing")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build racing: %v: %s", err, out)
	}
	x.setup()
	m, err := racing.GenerateMasterVersion(7301, racing.DefaultMasterVersion)
	mustFinance(t, err)
	mustFinance(t, x.repo.Initialize(x.ctx, m))
	program := x.activation(m)
	var papers [3]*discordgo.Message
	var batches [2]usecase.RacingHistoryReport
	for slot := range papers {
		// 通常開催の進行・名義の凍結はテストの準備。履歴CLIや閲覧には任せない。
		if slot > 0 {
			x.clock.set(program.Races[slot-1].Start)
		}
		status, err := x.ops.Reconcile(x.ctx, true)
		mustFinance(t, err)
		id := usecase.FinanceRaceID(x.week.Format(racingDate), slot+1)
		if status.NextRaceID != id || status.LatestRace.State != usecase.BettingOpen {
			t.Fatal("fixture did not open", id)
		}
		live := historyLiveChecksums(t, x.db)
		card := predictionSend(x, x.command("race", "next"), id, "発売中")
		paper := predictionSend(x, predictionClick(x, card, "競馬新聞"), id, "今回条件・勝率")
		papers[slot] = predictionSend(x, predictionClick(x, paper, "連対率"), id, "今回条件・連対率")
		checkPredictionIsolation(x, live, true)
		if slot < len(batches) {
			at := status.DatabaseTime.Add(time.Minute)
			before := x.week.AddDate(0, 0, 7*(slot-3))
			batches[slot] = predictionPublish(x, cfg, bin, at, before, slot)
		}
	}

	live := historyLiveChecksums(t, x.db)
	// 同時に残る3つの本人用メニューを、最新の競走が異なる状態で開き直す。
	normal, generated := 0, 0
	for slot, paper := range papers {
		if slot > 0 {
			normal += len(program.Races[slot-1].Entries)
			generated += batches[slot-1].Starts
		}
		id := usecase.FinanceRaceID(x.week.Format(racingDate), slot+1)
		horseID := program.Races[slot].Entries[0].HorseID
		value := fmt.Sprintf("%s:%d", id, horseID)
		horse := predictionHorse(x, paper, id, value, horseID)
		generatedHorse, normalHorse := 0, 0
		for _, batch := range batches[:slot] {
			generatedHorse += batch.Samples.ByHorse[horseID].Starts
		}
		for _, race := range program.Races[:slot] {
			for _, entry := range race.Entries {
				if entry.HorseID == horseID {
					normalHorse++
				}
			}
		}
		checkPredictionRecord(t, horse, "通算", normalHorse, generatedHorse)
		trainer := predictionSend(x, predictionClick(x, horse, "担当調教師"), id, "発売時点", "出遅れ率")
		checkPredictionRecord(t, trainer, "全厩舎の延べ出走（通算）", normal, generated)
		recent := predictionSend(x, predictionClick(x, trainer, "直近4週に切替"), id, "**直近4週**")
		recentGenerated, recentHorse := 0, 0
		if slot == 2 {
			recentGenerated = batches[1].Starts
			recentHorse = batches[1].Samples.ByHorse[horseID].Starts
		}
		checkPredictionRecord(t, recent, "全厩舎の延べ出走（直近4週）", normal, recentGenerated)
		back := predictionSend(x, predictionClick(x, recent, "今回の担当馬を選択", value), id, "**直近4週**")
		checkPredictionRecord(t, back, "当週を含む直近4週", normalHorse, recentHorse)
		view := predictionSend(x, predictionClick(x, back, "競馬新聞に戻る"), id, "今回条件・連対率", "**直近4週**")
		form := predictionSend(x, predictionClick(x, view, "紙面を選択", "戦績"), id, "競馬新聞｜戦績")
		if strings.Contains(predictionText(form), "・生成") != (slot == 2) {
			t.Fatal("wrong four-week sources after navigation", id)
		}
		t.Logf("%s all-stable starts: normal=%d generated=%d generated-in-4w=%d", id, normal, generated, recentGenerated)
	}
	// 一般ランキングは過去の新聞とは異なり、現在までの履歴をページ送りしても含む。
	first := predictionSend(x, x.command("race", "ranking", "kind", "trainer"), "1 / 2 ページ", "うち生成履歴")
	second := predictionSend(x, predictionClick(x, first, "次へ"), "2 / 2 ページ", "うち生成履歴")
	again := predictionSend(x, predictionClick(x, second, "前へ"), "1 / 2 ページ")
	if predictionText(again) != predictionText(first) {
		t.Fatal("ranking changed after pagination")
	}
	checkPredictionIsolation(x, live, true)
	x.noMoney()
}

func predictionHorse(x *ownerDB, paper *discordgo.Message, id, value string, horseID int) *discordgo.Message {
	t := x.t
	t.Helper()
	wrong := predictionClick(x, paper, "馬詳細を開く", value)
	wrong.Member.User.ID = "301"
	predictionSend(x, wrong, "本人のものではありません")
	horse := predictionSend(x, predictionClick(x, paper, "馬詳細を開く", value), id, "発売時点", fmt.Sprintf("馬ID %d）", horseID))

	// 発売案内・予告と同じ公開ボタンを、後日Discordから受け取る型で再現する。
	var post discordgo.Message
	raw := ownerJSON(t, discordgo.MessageSend{Components: interfaces.RacingPublicButtons(id)})
	mustFinance(t, json.Unmarshal([]byte(raw), &post))
	post.GuildID, post.ChannelID, post.Author = paper.GuildID, paper.ChannelID, paper.Author
	reopened := predictionSend(x, predictionClick(x, &post, "競馬新聞"), id)
	compared := predictionSend(x, predictionClick(x, reopened, "連対率"), id)
	list := predictionSend(x, predictionClick(x, &post, "馬詳細"), id, "出走馬を選択")
	direct := predictionSend(x, predictionClick(x, list, "出走馬を選択", value), id)
	if predictionText(compared) != predictionText(paper) || predictionText(direct) != predictionText(horse) {
		t.Fatal("publication changed a past paper or the two entry paths disagree", id)
	}
	return horse
}

func checkPredictionIsolation(x *ownerDB, before map[string]int64, browsing bool) {
	x.t.Helper()
	after := historyLiveChecksums(x.t, x.db)
	for table, sum := range before {
		if browsing && strings.HasSuffix(table, ".racing_discord_prompts") {
			continue // 本人用ボタンの発行・消費だけは想定された変更。
		}
		if got, ok := after[table]; !ok || got != sum {
			x.t.Fatal("unexpected side effect:", table)
		}
	}
}

// CLIプロセスだけのDBセッション時刻を、2つの通常発売の間に固定する。
// プロンプトの期限を検査する側のDB時計やグローバル設定は変えない。
func predictionPublish(x *ownerDB, cfg *mysql.Config, bin string, at, before time.Time, count int) usecase.RacingHistoryReport {
	t := x.t
	t.Helper()
	live := historyLiveChecksums(t, x.db)
	if cfg.Params == nil {
		cfg.Params = make(map[string]string)
	}
	cfg.Params["timestamp"] = strconv.FormatInt(at.Unix(), 10)
	run := func(out any, args ...string) {
		t.Helper()
		cmd := exec.CommandContext(x.ctx, bin, append([]string{"history"}, args...)...)
		cmd.Env = []string{"RACING_DB_DSN=" + cfg.FormatDSN()}
		body, err := cmd.Output()
		if err != nil {
			t.Fatalf("history %s: %v", args[0], err)
		}
		mustFinance(t, json.Unmarshal(body, out))
	}
	args := []string{"generate", "--seed", "20261201", "--weeks", "1", "--before", before.Format(racingDate)}
	var dry, applied, replay usecase.RacingHistoryReport
	var receipts []usecase.RacingHistoryReceipt
	run(&dry, append(args, "--dry-run")...)
	run(&receipts, "status")
	if len(receipts) != count || dry.Action != "dry-run" || dry.Slots != 14 || !dry.ScheduleValidated || !dry.ResultsValidated || len(dry.PlanDigest) != 64 {
		t.Fatal("unexpected preview or status")
	}
	args = append(args, "--apply", "--plan-digest", dry.PlanDigest)
	run(&applied, args...)
	run(&replay, args...)
	run(&receipts, "status")
	if applied.Action != "published" || replay.Action != "already-published" || len(receipts) != count+1 ||
		receipts[count].PlanDigest != dry.PlanDigest || !receipts[count].ImportedAt.Equal(at) ||
		applied.RacingHistoryReceipt != receipts[count] || replay.RacingHistoryReceipt != receipts[count] {
		t.Fatal("publication and receipt disagree")
	}
	checkPredictionIsolation(x, live, false)
	return dry
}

func checkPredictionRecord(t *testing.T, msg *discordgo.Message, title string, normal, generated int) {
	t.Helper()
	_, tail, ok := strings.Cut(predictionText(msg), "**"+title+"**　")
	row, _, _ := strings.Cut(tail, "\n")
	want := fmt.Sprintf("%d走", normal+generated)
	if normal+generated == 0 {
		want = "未出走（N/A）"
	}
	if !ok || !strings.HasPrefix(row, want) || generated == 0 && strings.Contains(row, "生成") ||
		generated > 0 && !strings.Contains(row, fmt.Sprintf("（通常%d・生成%d）", normal, generated)) {
		t.Fatalf("%s: expected normal=%d generated=%d, got %s", title, normal, generated, row)
	}
}

func predictionText(msg *discordgo.Message) string {
	var text strings.Builder
	for _, embed := range msg.Embeds {
		text.WriteString(embed.Description)
	}
	return text.String()
}

// DiscordGoが実際にシリアライズした本人応答だけをメモリ上で受け取る。
// 通信には接続せず、ACK以外の投稿や元の公開メッセージの編集も許さない。
type predictionTransport struct {
	acked bool
	reply *discordgo.Message
}

func (p *predictionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body == nil {
		return nil, errors.New("unexpected empty Discord request")
	}
	defer req.Body.Close()
	switch {
	case !p.acked && req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/callback"):
		var ack discordgo.InteractionResponse
		if err := json.NewDecoder(req.Body).Decode(&ack); err != nil || ack.Type != discordgo.InteractionResponseDeferredChannelMessageWithSource ||
			ack.Data == nil || ack.Data.Flags&discordgo.MessageFlagsEphemeral == 0 {
			return nil, errors.New("not a private acknowledgement")
		}
		p.acked = true
	case p.acked && p.reply == nil && req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, "/messages/@original"):
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		var edit struct {
			Mentions *discordgo.MessageAllowedMentions `json:"allowed_mentions"`
		}
		if json.Unmarshal(raw, &edit) != nil || edit.Mentions == nil || edit.Mentions.Parse == nil ||
			len(edit.Mentions.Parse)+len(edit.Mentions.Users)+len(edit.Mentions.Roles) != 0 || edit.Mentions.RepliedUser {
			return nil, errors.New("mentions not disabled")
		}
		p.reply = new(discordgo.Message)
		if err := json.Unmarshal(raw, p.reply); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("unexpected Discord request")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: make(http.Header)}, nil
}

func predictionSend(x *ownerDB, event *discordgo.InteractionCreate, want ...string) *discordgo.Message {
	t := x.t
	t.Helper()
	// 別レプリカでの処理と同じく操作ごとにハンドラを作り直す。
	h := interfaces.NewRacingDiscord(x.reads, nil, "100")
	h.SetPromptDB(x.db)
	wire := new(predictionTransport)
	session, err := discordgo.New("")
	mustFinance(t, err)
	session.Client.Transport = wire
	event.Member.Permissions = 0
	event.AppID, event.Token = "401", "fixture"
	ok, err := h.Handle(x.ctx, interfaces.RacingDiscordSession{Session: session, ApplicationID: event.AppID}, event)
	mustFinance(t, err)
	msg := wire.reply
	if !ok || msg == nil || msg.Content != "" || len(msg.Embeds) == 0 || len(msg.Components) > 5 {
		t.Fatal("missing or invalid private response")
	}
	msg.Flags, msg.GuildID, msg.ChannelID = discordgo.MessageFlagsEphemeral, event.GuildID, event.ChannelID
	msg.Author = &discordgo.User{ID: event.AppID, Bot: true}
	body := predictionText(msg)
	for _, embed := range msg.Embeds {
		if len(utf16.Encode([]rune(embed.Description))) > 4096 {
			t.Fatal("oversized embed")
		}
	}
	if len(utf16.Encode([]rune(body))) > 6000 || strings.HasSuffix(body, "…") {
		t.Fatal("oversized or truncated response")
	}
	for _, part := range want {
		if !strings.Contains(body, part) {
			t.Fatalf("missing %q in Discord response", part)
		}
	}
	for _, field := range []string{"Abilities", "Traits", "Condition", "Seed", "InputDigest", "Probability", "20261201", "購入済み", "残高", "300000045"} {
		if strings.Contains(body, field) {
			t.Fatal("private value in response", field)
		}
	}
	for _, trait := range racing.Traits() {
		if strings.Contains(body, trait.Name) || strings.Contains(body, trait.ID) {
			t.Fatal("trainer trait in Discord response")
		}
	}
	return msg
}

// 送信された選択肢を辿る。未表示の選択値をテスト側だけで組み立てない。
func predictionClick(x *ownerDB, from *discordgo.Message, label string, value ...string) *discordgo.InteractionCreate {
	x.t.Helper()
	e := x.command("", "")
	e.Message = from
	for _, row := range from.Components {
		for _, child := range row.(*discordgo.ActionsRow).Components {
			d := discordgo.MessageComponentInteractionData{ComponentType: child.Type()}
			switch c := child.(type) {
			case *discordgo.Button:
				if !c.Disabled && c.Label == label && len(value) == 0 {
					d.CustomID = c.CustomID
				}
			case *discordgo.SelectMenu:
				if !c.Disabled && c.Placeholder == label && len(value) == 1 {
					for _, option := range c.Options {
						if option.Value == value[0] {
							d.CustomID, d.Values = c.CustomID, value
						}
					}
				}
			}
			if d.CustomID != "" {
				e.Data = d
				return e
			}
		}
	}
	x.t.Fatalf("missing control %q %v", label, value)
	return nil
}
