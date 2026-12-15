package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/FEATO-org/support-feato-system/config"
	"github.com/bwmarrin/discordgo"
)

// ブランチ・タグでは判定しない。単一プロセスは分散ロックではなく運用者の明示確認。
// lifecycle がモードと実際の READY の Application ID を終了直前にも照合する。
func (s *commandSync) cleanupPolicy(cfg config.DiscordSettings) *commandCleanup {
	if !cfg.DeleteCommandsOnShutdown {
		return nil
	}
	if cfg.AppMode != "development" || !cfg.SingleProcess || !config.ValidDiscordID(cfg.DevelopmentApplicationID) ||
		cfg.DevelopmentApplicationID != s.client.ApplicationID {
		log.Print("discord job=command_cleanup status=disabled reason=unsafe_configuration")
		return nil
	}
	return &commandCleanup{developmentMode: "development", applicationID: cfg.DevelopmentApplicationID, run: s.cleanup}
}

func (s *commandSync) cleanup(ctx context.Context) error {
	if s.unmanaged {
		log.Print("discord job=command_cleanup status=disabled reason=unmanaged")
		return errUnmanaged
	}
	var failed bool
	for _, guild := range s.allowed {
		for _, receipt := range s.applied[guild] {
			if err := ctx.Err(); err != nil {
				return err
			}
			if receipt.application != s.client.ApplicationID || receipt.guild != guild ||
				!config.ValidDiscordID(receipt.id) || s.registry.handlers[receipt.key] == nil {
				failed = true
				continue
			}
			err := s.request(ctx, guild, "delete", receipt.key.name, receipt.id, func(opts ...discordgo.RequestOption) error {
				return s.client.Session.ApplicationCommandDelete(receipt.application, guild, receipt.id, opts...)
			})
			if err != nil {
				failed = true
				// 終了期限が短いため429で無理に連続送信しない。残りは次回起動時に同期。
				if time.Now().Before(s.notBefore) {
					break
				}
			}
		}
		if time.Now().Before(s.notBefore) {
			break
		}
	}
	if failed {
		return errors.New("incomplete command cleanup")
	}
	return nil
}
