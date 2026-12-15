package interfaces

import (
	"context"
	"errors"
	"strings"

	"github.com/FEATO-org/support-feato-system/domain/model"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
	"github.com/go-sql-driver/mysql"
)

type DiscordCommandInterfaces interface {
	WithContext(context.Context) DiscordCommandInterfaces
	BuildCommands() []*discordgo.ApplicationCommand
	BuildCommandHandlers() map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate)
	BuildMessageComponentHandlers() map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate)
}

type systemUserCreator interface {
	CreateSystemUser(context.Context, string, string, string, string) (*model.SystemUser, error)
}

type discordCommandInterfaces struct {
	ctx           context.Context
	dice          *usecase.Dice
	character     *usecase.Character
	systemUser    systemUserCreator
	allowedGuilds map[string]bool
}

// BuildMessageHandlers implements DiscordCommandInterfaces.
func (di *discordCommandInterfaces) BuildMessageComponentHandlers() map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate) {
	return map[string]func(s *discordgo.Session, i *discordgo.InteractionCreate){}
}

// BuildCommands implements DiscordCommandInterfaces.
func (di *discordCommandInterfaces) BuildCommands() []*discordgo.ApplicationCommand {
	admin := int64(discordgo.PermissionAdministrator)
	dm := false
	return []*discordgo.ApplicationCommand{
		{
			Type:        discordgo.ChatApplicationCommand,
			Name:        "dice",
			Description: "dice roll",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Name:        "dice-option",
					Description: "[dice]d[men](+[dice]d[men])...",
					Type:        discordgo.ApplicationCommandOptionString,
					Required:    true,
				},
			},
		},
		{
			Type:        discordgo.ChatApplicationCommand,
			Name:        "generate-character",
			Description: "Generate character",
			Options: []*discordgo.ApplicationCommandOption{
				{
					Name:        "gender",
					Description: "set gender",
					Required:    false,
					Type:        discordgo.ApplicationCommandOptionString,
					Choices: []*discordgo.ApplicationCommandOptionChoice{
						{
							Name:  "male",
							Value: "male",
						},
						{
							Name:  "female",
							Value: "female",
						},
					},
				},
			},
		},
		{
			Type:                     discordgo.ChatApplicationCommand,
			Name:                     "create-system-user",
			Description:              "管理者ユーザーを登録する",
			DefaultMemberPermissions: &admin,
			DMPermission:             &dm,
		},
	}
}

func NewDiscordCommandInterfaces(ctx context.Context, dice *usecase.Dice, character *usecase.Character, systemUser systemUserCreator, guildIDs ...string) DiscordCommandInterfaces {
	allowed := make(map[string]bool, len(guildIDs))
	for _, id := range guildIDs {
		if id = strings.TrimSpace(id); validRacingDiscordID(id) {
			allowed[id] = true
		}
	}
	return &discordCommandInterfaces{ctx: ctx, dice: dice, character: character, systemUser: systemUser, allowedGuilds: allowed}
}

func slashCommandData(i *discordgo.InteractionCreate) (discordgo.ApplicationCommandInteractionData, bool) {
	if i == nil || i.Interaction == nil || i.Type != discordgo.InteractionApplicationCommand {
		return discordgo.ApplicationCommandInteractionData{}, false
	}
	d, ok := i.Data.(discordgo.ApplicationCommandInteractionData)
	return d, ok && d.CommandType == discordgo.ChatApplicationCommand
}

func (di *discordCommandInterfaces) BuildCommandHandlers() map[string]func(*discordgo.Session, *discordgo.InteractionCreate) {
	handlers := make(map[string]func(*discordgo.Session, *discordgo.InteractionCreate))
	bind := func(name string, run func(*commandRequest)) {
		handlers[name] = func(s *discordgo.Session, i *discordgo.InteractionCreate) {
			data, ok := slashCommandData(i)
			if !ok || data.Name != name || s == nil {
				return
			}
			r := &commandRequest{ctx: di.ctx, session: s, interaction: i.Interaction, data: data}
			if !validRacingDiscordID(i.ID) || !validRacingDiscordID(i.AppID) || i.Token == "" {
				r.logFailure("interaction")
				return
			}
			run(r)
		}
	}
	bind("dice", di.rollDice)
	bind("generate-character", di.generateCharacter)
	bind("create-system-user", di.createSystemUser)
	return handlers
}

// SDK の StringValue は型が異なると panic するため、選択肢の名前・型・個数も確認する。
func (r *commandRequest) stringOption(name string) (string, bool) {
	options := r.data.Options
	if len(options) != 1 || options[0] == nil || options[0].Name != name || options[0].Type != discordgo.ApplicationCommandOptionString {
		return "", false
	}
	value, ok := options[0].Value.(string)
	return value, ok && value != ""
}

func (di *discordCommandInterfaces) rollDice(r *commandRequest) {
	const invalid = "ダイスの指定を確認してください（例：2d6+3）。"
	query, ok := r.stringOption("dice-option")
	if !ok {
		r.fail("input", invalid)
		return
	}
	dice, err := di.dice.DiceRoll(query)
	if err != nil {
		r.fail("input", invalid)
		return
	}
	r.reply(dice.GetResult(), false)
}

func (di *discordCommandInterfaces) generateCharacter(r *commandRequest) {
	var gender string
	if len(r.data.Options) != 0 {
		var ok bool
		gender, ok = r.stringOption("gender")
		if !ok || (gender != "male" && gender != "female") {
			r.fail("input", "性別は male・female のどちらかを選ぶか、省略してください。")
			return
		}
	}
	character, err := di.character.CharacterGenerate(gender)
	if err != nil || character == nil {
		r.fail("generator", commandUnavailable)
		return
	}
	r.reply("名前："+character.GetName()+"\nふりがな："+character.GetNameHiragana()+"\n性別："+character.GetGender(), false)
}

func (di *discordCommandInterfaces) createSystemUser(r *commandRequest) {
	i := r.interaction
	m := i.Member
	// 登録時の表示制限は認可の根拠にしない。DM の User や Bot 自身の権限も使わない。
	if !di.allowedGuilds[i.GuildID] || i.Context != discordgo.InteractionContextGuild || i.User != nil ||
		m == nil || m.User == nil || m.User.Bot || m.User.System || !validRacingDiscordID(m.User.ID) ||
		(m.GuildID != "" && m.GuildID != i.GuildID) || m.Permissions&discordgo.PermissionAdministrator == 0 {
		r.fail("permission", "この操作は許可されたサーバーの管理者のみ利用できます。")
		return
	}
	if len(r.data.Options) != 0 {
		r.fail("input", "コマンドの指定を確認してください。")
		return
	}
	state := r.session.State
	guild, err := state.Guild(i.GuildID)
	if err != nil || guild == nil {
		r.fail("guild", commandUnavailable)
		return
	}
	// State.Guild が返すポインタは Gateway から更新される。ロック内で必要な値だけを取り出す。
	state.RLock()
	name, available := guild.Name, guild.ID == i.GuildID && !guild.Unavailable
	state.RUnlock()
	if !available || name == "" {
		r.fail("guild", commandUnavailable)
		return
	}

	// Discord に非公開の初回応答が届いた場合だけ書き込み、以後は原応答を編集する。
	if !r.deferPrivate() {
		return
	}
	_, err = di.systemUser.CreateSystemUser(r.ctx, m.User.ID, i.GuildID, "", name)
	if err != nil {
		var dbErr *mysql.MySQLError
		if errors.As(err, &dbErr) && dbErr != nil && dbErr.Number == 1062 {
			r.fail("duplicate", "すでに登録されています。")
			return
		}
		r.fail("registration", commandUnavailable)
		return
	}
	r.reply("登録完了", true)
}
