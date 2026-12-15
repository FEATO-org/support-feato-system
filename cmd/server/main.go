package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/FEATO-org/support-feato-system/infrastructure"
	"github.com/FEATO-org/support-feato-system/interfaces"
	"github.com/FEATO-org/support-feato-system/usecase"
	"github.com/bwmarrin/discordgo"
)

func main() {
	log.SetFlags(log.Llongfile)
	if err := run(); err != nil {
		log.Printf("server stopped: %v", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	dbtx, err := config.NewDB()
	if err != nil {
		return err
	}
	defer dbtx.Close()
	checkDatabase(ctx, dbtx)
	discordToken := os.Getenv("DISCORD_TOKEN")
	guildIDList := strings.Split(os.Getenv("GUILD_IDS"), ",")
	racingConfig := config.DefaultRacingOperationsConfig()
	discordConfig := config.NewDiscordConfig()
	p2pEarthquakeConfig := config.NewP2PEarthquake()

	dice := usecase.NewDice()
	character := usecase.NewCharacter(infrastructure.NewCharacterGenerator())
	systemUser := usecase.NewSystemUser(infrastructure.NewSystemUserRepository(dbtx))

	discordCommandInterfaces := interfaces.NewDiscordCommandInterfaces(ctx, dice, character, systemUser, guildIDList...)

	discordInterfaces := interfaces.NewDiscordInterfaces(discordCommandInterfaces, guildIDList, *discordConfig)

	var racingWorkers sync.WaitGroup
	defer func() {
		cancel()
		racingWorkers.Wait()
	}()
	financeStore := infrastructure.NewRacingFinanceRepository(dbtx)
	finance := usecase.NewRacingFinance(financeStore)
	ops := usecase.NewRacingOperations(financeStore, finance)
	startRacingFinance(ctx, &racingWorkers, ops, racingConfig)

	// discordへの接続と初期化処理
	dg, err := discordgo.New("Bot " + discordToken)
	if err != nil {
		return fmt.Errorf("create Discord session: %w", err)
	}
	dg.AddHandlerOnce(func(s *discordgo.Session, r *discordgo.Ready) {
		log.Printf("Logged in as: %v#%v", s.State.User.Username, s.State.User.Discriminator)
	})
	if err := dg.Open(); err != nil {
		for err != nil && ctx.Err() == nil {
			log.Print("Discord gateway unavailable; racing finance worker remains active")
			timer := time.NewTimer(15 * time.Second)
			select {
			case <-timer.C:
				err = dg.Open()
			case <-ctx.Done():
				timer.Stop()
			}
		}
		if err != nil {
			return nil
		}
	}
	fmt.Println("Bot open connection.  Press CTRL-C to exit.")
	startRacingDiscord(ctx, &racingWorkers, dbtx, dg, guildIDList, racingConfig, financeStore, ops, finance)

	notifier := infrastructure.NewEEWDiscordNotifier(dg, discordConfig.NotifyChannelID)
	p2pEarthquakeInterfaces := interfaces.NewP2PEarthquakeInterfaces(*p2pEarthquakeConfig, ctx, usecase.NewEEW(notifier))

	// コマンドやハンドラーの登録
	discordInterfaces.CreateApplicationCommand(dg)
	discordInterfaces.AddCommandHandler(dg)
	discordInterfaces.AddMessageHandler(dg)
	discordInterfaces.AddGuildLeaveHandler(dg)
	discordInterfaces.AddComponentHandler(dg)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := p2pEarthquakeInterfaces.ReceiveEEW(); err != nil {
			log.Printf("EEW receiver: %v", err)
		}
	}()

	fmt.Println("Bot is now running.")

	<-ctx.Done()
	<-done
	racingWorkers.Wait()
	// discordInterfaces.DeleteApplicationCommands(dg)
	dg.Close()
	fmt.Println("Bot is shutdown.")
	return nil
}

// checkDatabase reports a bounded startup probe without preventing the bot from
// starting during a transient database outage. Racing workers retain their retries.
func checkDatabase(ctx context.Context, db *sql.DB) {
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := db.PingContext(probe); err != nil {
		if ctx.Err() == nil {
			log.Printf("database job=startup_ping %s", racingFailureFields(err))
		}
		return
	}
	log.Print("database job=startup_ping status=ok")
}
