package infrastructure

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

// 実際の Slash → 確認token → 金融 → 本人表示を通す。外部 Discord API だけは使わない。
type win5Client struct {
	private           bool
	body              string
	controls          []discordgo.MessageComponent
	failAck, failEdit bool
	sends             int
	recipient         string
}

func (c *win5Client) Acknowledge(_ context.Context, _ *discordgo.Interaction, p bool) error {
	c.private = p
	return nil
}
func (c *win5Client) AcknowledgeUpdate(_ context.Context, i *discordgo.Interaction) error {
	c.private = i.Message.Flags&discordgo.MessageFlagsEphemeral != 0
	if c.failAck {
		return errFinanceFault
	}
	return nil
}
func (c *win5Client) Edit(_ context.Context, _ *discordgo.Interaction, text string, buttons []discordgo.MessageComponent) error {
	if c.failEdit {
		return errFinanceFault
	}
	c.body, c.controls = text, buttons
	return nil
}

func (c *win5Client) OpenRacingDM(_ context.Context, user string) (*discordgo.Channel, error) {
	c.recipient = user
	return &discordgo.Channel{ID: "723", Type: discordgo.ChannelTypeDM, Recipients: []*discordgo.User{{ID: user}}}, nil
}
func (c *win5Client) RacingDMChannel(ctx context.Context, id string) (*discordgo.Channel, error) {
	return c.OpenRacingDM(ctx, c.recipient)
}
func (c *win5Client) RacingDMMessage(context.Context, string, string) (*discordgo.Message, error) {
	return nil, errors.New("unexpected message lookup")
}
func (c *win5Client) SendRacingDM(_ context.Context, id, body string) (string, error) {
	if id != "723" {
		return "", errors.New("not private")
	}
	c.body = body
	c.sends++
	return "774", nil
}

func TestWin5MariaDBDiscord(t *testing.T) {
	x := newWin5Test(t, "UI", 10, 2, false, false)
	a := interfaces.NewRacingDiscord(x.read, x.f, "901")
	a.SetPromptDB(x.db)
	c := new(win5Client)
	handle := func(user, key, value string, expectError bool) {
		t.Helper()
		i := &discordgo.Interaction{ID: x.token(), GuildID: "901", ChannelID: "903", Member: &discordgo.Member{User: &discordgo.User{ID: user}}}
		if key == "" {
			i.Type = discordgo.InteractionApplicationCommand
			i.Data = discordgo.ApplicationCommandInteractionData{Name: "race", Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: "win5", Type: discordgo.ApplicationCommandOptionSubCommand}}}
		} else {
			i.Type = discordgo.InteractionMessageComponent
			i.Message = &discordgo.Message{Flags: discordgo.MessageFlagsEphemeral}
			d := discordgo.MessageComponentInteractionData{CustomID: key, ComponentType: discordgo.ButtonComponent}
			if value != "" {
				d.Values = []string{value}
				d.ComponentType = discordgo.SelectMenuComponent
			}
			i.Data = d
		}
		ok, err := a.Handle(x.ctx, c, &discordgo.InteractionCreate{Interaction: i})
		if !ok || !c.private || (err != nil) != expectError || len(utf16.Encode([]rune(c.body))) > 1990 || strings.Contains(c.body, "Parts") || strings.Contains(c.body, "seed") {
			t.Fatalf("private interaction: %v %v %s", ok, err, c.body)
		}
	}
	button := func(index int) string {
		t.Helper()
		if len(c.controls) != 1 {
			t.Fatal(c.body)
		}
		return c.controls[0].(discordgo.ActionsRow).Components[index].(discordgo.Button).CustomID
	}
	confirm := func(amount string) string {
		t.Helper()
		handle("101", "", "", false)
		handle("101", button(0), "", false)
		for step := 0; step < 6; step++ {
			if len(c.controls) != 1 {
				t.Fatal("expected next control", c.body)
			}
			menu := c.controls[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
			v := "1"
			if step == 5 {
				v = amount
			}
			if len(menu.CustomID) > 100 || len(menu.Options) > 10 || len(menu.Options) < 4 {
				t.Fatal(menu)
			}
			handle("101", menu.CustomID, v, false)
		}
		if !strings.Contains(c.body, "元本込み") || !strings.Contains(c.body, "倍") || !strings.Contains(c.body, "1番") || !strings.Contains(c.body, x.id(4)) {
			t.Fatal(c.body)
		}
		return button(0)
	}
	id := confirm("40")
	handle("102", id, "", false)
	if !strings.Contains(c.body, "本人") || x.view("102").Ticket.ID != 0 {
		t.Fatal("foreign claim", c.body)
	}
	c.failAck = true
	handle("101", id, "", true)
	c.failAck = false
	if x.view("101").Ticket.ID != 0 {
		t.Fatal("ack failure reached finance")
	}
	id = confirm("40")
	// 再起動を跨いでもDB prompt と本人の紐付けを維持。
	a = interfaces.NewRacingDiscord(x.read, x.f, "901")
	a.SetPromptDB(x.db)
	c.failEdit = true
	handle("101", id, "", true)
	c.failEdit = false
	handle("101", id, "", false)
	if x.view("101").Ticket.Stake != 40 || p5Count(t, x.db, "SELECT COUNT(*) FROM racing_win5_tickets") != 1 {
		t.Fatal("repeated trade")
	}
	handle("101", confirm("80"), "", false)
	if len(c.controls) != 0 || !strings.Contains(c.body, "変更") || x.view("101").Ticket.Stake != 80 {
		t.Fatal(c.body)
	}
	handle("101", "", "", false)
	handle("101", button(1), "", false)
	handle("101", button(0), "", false)
	if len(c.controls) != 0 || !strings.Contains(c.body, "取り消し") || x.view("101").Ticket.ID != 0 {
		t.Fatal(c.body)
	}
	id = confirm("100")
	_, err := x.db.ExecContext(x.ctx, "UPDATE racing_discord_prompts SET expires_us=1")
	mustFinance(t, err)
	handle("101", id, "", false)
	if x.view("101").Ticket.ID != 0 {
		t.Fatal("expired order committed")
	}
	report, err := x.f.Audit(x.ctx)
	mustFinance(t, err)
	if report.OpenTickets != 0 {
		t.Fatal(report)
	}
}

func TestWin5MariaDBDM(t *testing.T) {
	x := newWin5Test(t, "DM", 10, 4, false, true)
	ctx := x.ctx
	store := NewRacingDeliveryRepository(x.db)
	for _, user := range []string{"102", "103", "104"} {
		x.write(x.order(user, x.line(), 50))
	}
	for _, user := range []string{"102", "104"} {
		mustFinance(t, x.repo.SetRacingDMSetting(ctx, user, x.token(), true))
	}
	x.run(0, false)
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	if v := x.view("102"); v.Legs[0].WinnerID != 0 {
		t.Fatal("not yet public", v)
	}
	_, err := x.f.CancelRace(ctx, x.id(1), "isolated")
	mustFinance(t, err)
	_, err = x.f.SettleRace(ctx, x.id(1))
	mustFinance(t, err)
	mustFinance(t, x.f.ReconcileWin5(ctx, x.week, false))
	mustFinance(t, x.repo.SetRacingDMSetting(ctx, "104", x.token(), false))
	for i := 0; i < 2; i++ {
		mustFinance(t, store.ReconcileDM(ctx, "901"))
		if p5Count(t, x.db, "SELECT COUNT(*) FROM racing_dm_delivery_jobs") != 0 || x.view("102").Final {
			t.Fatal("before public proof")
		}
		_, err := x.db.ExecContext(ctx, "INSERT INTO racing_delivery_jobs(job_key,kind,subject,destination,status,created_us,updated_us,published_us) VALUES (?,'result',?,'903','done',1,2,3)", "win5-test-"+strconv.Itoa(i), x.id(i))
		mustFinance(t, err)
	}
	mustFinance(t, store.ReconcileDM(ctx, "901"))
	mustFinance(t, store.ReconcileDM(ctx, "901"))
	if p5Count(t, x.db, "SELECT COUNT(*) FROM racing_dm_delivery_jobs") != 1 {
		t.Fatal("duplicate or unauthorized DM")
	}
	j, ok, err := store.ClaimDM(ctx, time.Minute)
	mustFinance(t, err)
	if !ok || j.User != "102" || j.RaceID != usecase.Win5ID(x.week) {
		t.Fatal(j)
	}
	_, err = x.db.ExecContext(ctx, "UPDATE racing_dm_delivery_jobs SET lease_until_us=1")
	mustFinance(t, err)
	expectFinance(t, store.CheckpointDM(ctx, j), usecase.ErrDeliveryLease)
	// 送信不明を運用者が「未送信」と確認したケース。通常競走IDの解析は変更しない。
	_, err = x.db.ExecContext(ctx, "UPDATE racing_dm_delivery_jobs SET status='failed',send_uncertain=1")
	mustFinance(t, err)
	c := new(win5Client)
	admin := interfaces.NewRacingAdminDiscord(x.repo, nil, NewRacingAdminJobRepository(x.db), nil, []string{"901"}, nil)
	admin.SetDeliveryDiagnostics(store)
	i := &discordgo.Interaction{ID: x.token(), GuildID: "901", ChannelID: "903", Member: &discordgo.Member{User: &discordgo.User{ID: "902"}, Permissions: discordgo.PermissionAdministrator}, Type: discordgo.InteractionApplicationCommand}
	i.Data = discordgo.ApplicationCommandInteractionData{Name: "race-admin", Options: []*discordgo.ApplicationCommandInteractionDataOption{{Name: "dm-retry", Type: discordgo.ApplicationCommandOptionSubCommand, Options: []*discordgo.ApplicationCommandInteractionDataOption{
		{Name: "race-id", Type: discordgo.ApplicationCommandOptionString, Value: j.RaceID},
		{Name: "user", Type: discordgo.ApplicationCommandOptionUser, Value: j.User},
		{Name: "confirmed-absent", Type: discordgo.ApplicationCommandOptionBoolean, Value: true},
	}}}}
	if ok, err := admin.Handle(ctx, c, &discordgo.InteractionCreate{Interaction: i}); !ok || err != nil || !c.private || len(c.controls) != 1 {
		t.Fatal("admin prompt", err, c.body)
	}
	i.Type, i.ID = discordgo.InteractionMessageComponent, x.token()
	i.Data = discordgo.MessageComponentInteractionData{CustomID: c.controls[0].(discordgo.ActionsRow).Components[0].(discordgo.Button).CustomID}
	if ok, err := admin.Handle(ctx, c, &discordgo.InteractionCreate{Interaction: i}); !ok || err != nil || !c.private || p5Count(t, x.db, "SELECT COUNT(*) FROM racing_dm_delivery_jobs WHERE status='pending'") != 1 {
		t.Fatal("admin apply", err, c.body)
	}
	w := interfaces.RacingDMWorker{Store: store, Reader: x.read, Client: c, Guild: "901", BotID: "9901"}
	mustFinance(t, w.RunOnce(ctx))
	mustFinance(t, w.RunOnce(ctx))
	if c.sends != 1 || c.recipient != "102" || !strings.Contains(c.body, "中止返還") || !strings.Contains(c.body, "収支 +0") || strings.Contains(c.body, "債務") {
		t.Fatal(c.sends, c.recipient, c.body)
	}
}

func TestWin5Command(t *testing.T) {
	found := 0
	for _, c := range interfaces.RacingDiscordCommands() {
		if c.Name != "race" {
			continue
		}
		for _, option := range c.Options {
			if option.Name == "win5" && option.Type == discordgo.ApplicationCommandOptionSubCommand {
				found++
				if len(option.Options) != 1 || option.Options[0].Name != "week" || option.Options[0].Required {
					t.Fatal("invalid week option")
				}
			}
		}
	}
	if found != 1 {
		t.Fatalf("expected one /race win5, got %d", found)
	}
}
