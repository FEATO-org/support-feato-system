package interfaces

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/FEATO-org/support-feato-system/domain/racing"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

type courseTestReader struct {
	*racingFakeReader
	courses []usecase.RacingCourse
	races   map[string]usecase.RacingCourseContext
}

func (r *courseTestReader) Courses(context.Context) ([]usecase.RacingCourse, error) {
	return r.courses, nil
}
func (r *courseTestReader) CourseForRace(_ context.Context, race string) (usecase.RacingCourseContext, error) {
	c, ok := r.races[race]
	if !ok {
		return c, usecase.ErrFinanceMissing
	}
	return c, nil
}

func courseFixture() *courseTestReader {
	f := &courseTestReader{racingFakeReader: &racingFakeReader{card: racingRaceCard()}, races: map[string]usecase.RacingCourseContext{}}
	for _, c := range racing.Courses() {
		f.courses = append(f.courses, usecase.RacingCourse{ID: c.ID, Name: c.Name, Direction: c.Direction, Surface: "芝", Straight: c.Straight, Corner: c.Corner, Slope: c.Slope, Distances: c.Distances})
	}
	f.races["2027-01-04/01"] = usecase.RacingCourseContext{RaceID: "2027-01-04/01", Course: f.courses[0], Distance: 1600, Going: "good", Frozen: true}
	f.races["2027-01-04/02"] = usecase.RacingCourseContext{RaceID: "2027-01-04/02", Course: f.courses[2], Distance: 1200, Going: "good", Frozen: true}
	return f
}

func TestRacingCourseAllVenuesAndChoices(t *testing.T) {
	reader := courseFixture()
	s := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	actor := racingActor{"100", "200", "300"}
	body, buttons, err := s.courseList(t.Context(), actor, "")
	if err != nil || len(buttons) != 1 {
		t.Fatal(body, err)
	}
	menu := buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	if len(menu.Options) != 6 {
		t.Fatalf("got %d venues", len(menu.Options))
	}
	expected := []struct {
		name, direction, corner, slope, distance string
		straight                                 int
	}{
		{"連邦競馬場", "左回り", "緩やか", "直線に弱い坂", "3200", 550},
		{"皇国競馬場", "右回り", "標準", "ゴール前に強い坂", "3600", 400},
		{"八洲競馬場", "右回り", "急", "平坦", "2600", 280},
		{"アメスト競馬場", "左回り", "急", "平坦", "1000", 250},
		{"東亜競馬場", "左回り", "標準", "平坦", "2400", 350},
		{"東日本競馬場", "右回り", "標準", "中盤に中程度の坂", "3200", 450},
	}
	for i, want := range expected {
		if !strings.Contains(body, want.name) || menu.Options[i].Value != fmt.Sprint(i+1) {
			t.Fatalf("list: %s %+v", body, menu.Options)
		}
		got, back, err := s.handleCommand(t.Context(), racingInvocation{root: "race", name: "course", options: map[string]*discordgo.ApplicationCommandInteractionDataOption{"name": {Type: discordgo.ApplicationCommandOptionString, Value: fmt.Sprint(i + 1)}}}, actor)
		if err != nil || len(back) != 1 {
			t.Fatalf("course %d: %v", i+1, err)
		}
		for _, part := range []string{want.name, want.direction, want.corner, want.slope, want.distance, fmt.Sprintf("%dm", want.straight), racingCourseNote} {
			if !strings.Contains(got, part) {
				t.Fatalf("course %d missing %q: %s", i+1, part, got)
			}
		}
		if len(utf16.Encode([]rune(got))) > 1990 {
			t.Fatalf("detail too long: %d", i)
		}
	}
	for _, invalid := range []string{"0", "7", "01", "other", "-1"} {
		_, _, err := s.showCourse(t.Context(), actor, 0, "")
		if err == nil {
			t.Fatal("unknown course allowed")
		}
		_, _, err = s.handleCoursePrompt(t.Context(), racingPrompt{actor: actor, action: "course:select"}, invalid)
		if err == nil {
			t.Fatalf("selection accepted %q", invalid)
		}
	}
}

func TestRacingCourseRaceBoundNavigationAndAccess(t *testing.T) {
	reader := courseFixture()
	// A saved historical course is intentionally different from today's course.
	old := reader.races["2027-01-04/01"]
	old.Course.Straight = 525
	old.DiffersFromCurrent = true
	reader.races[old.RaceID] = old
	s := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	now := time.Date(2027, 1, 5, 0, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	client := new(racingFakeDiscord)
	click := racingClick("300", "901", racingPublicPrefix+"course:"+old.RaceID)
	ok, err := s.Handle(t.Context(), client, click)
	if !ok || err != nil || !client.private || !strings.Contains(client.text, "525m") || !strings.Contains(client.text, "現在のガイドと異なります") {
		t.Fatalf("historical %v %v %q", ok, err, client.text)
	}
	back := racingButton(t, client)
	other := racingClick("301", "902", back)
	s.Handle(t.Context(), client, other)
	if !strings.Contains(client.text, "本人") {
		t.Fatalf("other user: %s", client.text)
	}
	wrongChannel := racingClick("300", "903", back)
	wrongChannel.ChannelID = "201"
	s.Handle(t.Context(), client, wrongChannel)
	if !strings.Contains(client.text, "本人") {
		t.Fatalf("other channel: %s", client.text)
	}
	wrongGuild := racingClick("300", "904", back)
	wrongGuild.GuildID = "101"
	s.Handle(t.Context(), client, wrongGuild)
	if !strings.Contains(client.text, "サーバー") {
		t.Fatalf("other guild: %s", client.text)
	}
	s.Handle(t.Context(), client, racingClick("300", "905", back))
	menu := client.buttons[0].(discordgo.ActionsRow).Components[0].(discordgo.SelectMenu)
	selectClick := racingClick("300", "906", menu.CustomID)
	selectClick.Data = discordgo.MessageComponentInteractionData{CustomID: menu.CustomID, Values: []string{"1"}}
	s.Handle(t.Context(), client, selectClick)
	if !strings.Contains(client.text, "525m") || !strings.Contains(client.text, old.RaceID) {
		t.Fatalf("lost race context: %s", client.text)
	}
	back = racingButton(t, client)
	now = now.Add(3 * time.Minute)
	s.Handle(t.Context(), client, racingClick("300", "907", back))
	if !strings.Contains(client.text, "期限切れ") {
		t.Fatalf("expired accepted: %s", client.text)
	}

	// A public action remains available to a newly restarted handler and is bound
	// to its own race even if Next has moved to another slot.
	restarted := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	reader.card.ID = "2027-01-04/02"
	restarted.Handle(t.Context(), client, click)
	if !strings.Contains(client.text, "525m") || !strings.Contains(client.text, old.RaceID) {
		t.Fatal(client.text)
	}
	restarted.Handle(t.Context(), client, racingClick("300", "908", racingPublicPrefix+"course:2027-01-04/02"))
	if !strings.Contains(client.text, "八洲競馬場") {
		t.Fatal(client.text)
	}
	restarted.Handle(t.Context(), client, racingClick("300", "909", racingPublicPrefix+"course:2027-01-04/14"))
	if !strings.Contains(client.text, "見つかりません") {
		t.Fatal(client.text)
	}
}

func TestRacingNextCourseButton(t *testing.T) {
	reader := courseFixture()
	s := NewRacingDiscord(reader, new(racingFakeFinance), "100")
	client := new(racingFakeDiscord)
	if ok, err := s.Handle(t.Context(), client, racingCommand("300", "race", "next")); !ok || err != nil || !client.private {
		t.Fatal(ok, err)
	}
	if got := racingButton(t, client); got != racingPublicPrefix+"course:"+reader.card.ID {
		t.Fatal(got)
	}
	for _, row := range RacingPublicButtons(reader.card.ID) {
		if len(row.(discordgo.ActionsRow).Components) > 5 {
			t.Fatal("too many buttons")
		}
	}
}

func TestRacingCoursePartialLegacyFields(t *testing.T) {
	course := usecase.RacingCourse{ID: 1}
	body, err := racingCourseDetail(course, &usecase.RacingCourseContext{RaceID: "2027-01-04/01", Course: course, Frozen: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"名称不明", "馬場種別 不明", "最終直線 不明", "開催距離 不明", "距離 不明", "馬場 —"} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s: %s", want, body)
		}
	}
}

type courseDeliveryClient struct {
	deliveryFakeClient
	components []discordgo.MessageComponent
}

func (c *courseDeliveryClient) SendRacingNotice(ctx context.Context, channel, body string, components []discordgo.MessageComponent) (string, error) {
	c.components = components
	return c.SendRacingMessage(ctx, channel, body)
}
func (c *courseDeliveryClient) EditRacingNotice(ctx context.Context, channel, id, body string, components []discordgo.MessageComponent) error {
	c.components = components
	return c.EditRacingMessage(ctx, channel, id, body)
}
func TestRacingCourseButtonDeliveryAndRecovery(t *testing.T) {
	for _, kind := range []string{"open", "reminder"} {
		for _, existing := range []string{"", "345"} {
			t.Run(kind+"/"+existing, func(t *testing.T) {
				store := &deliveryReminderStore{deliveryFakeStore: deliveryFakeStore{failCheckpoint: -1}, allowed: true}
				client := &courseDeliveryClient{}
				card := racingRaceCard()
				w := RacingDeliveryWorker{Store: store, Reader: &deliveryFakeReader{card: card}, Client: client, Channel: "123", Guild: "999", Messages: true}
				job := usecase.RacingDeliveryJob{Kind: kind, Subject: card.ID, Destination: "123", MessageID: existing}
				if err := w.deliver(t.Context(), job); err != nil {
					t.Fatal(err)
				}
				if len(client.components) != 2 {
					t.Fatalf("components: %+v", client.components)
				}
				for n, want := range [][]string{{"tickets", "bet"}, {"course", "paper", "horse", "trainer"}} {
					row := client.components[n].(discordgo.ActionsRow)
					if len(row.Components) != len(want) {
						t.Fatalf("buttons: %+v", row.Components)
					}
					for i, action := range want {
						button := row.Components[i].(discordgo.Button)
						if button.CustomID != racingPublicPrefix+action+":"+card.ID {
							t.Fatal(button.CustomID)
						}
					}
				}
				if existing == "" && client.sends != 1 || existing != "" && client.edits != 1 {
					t.Fatalf("sends %d edits %d", client.sends, client.edits)
				}
			})
		}
	}
}
