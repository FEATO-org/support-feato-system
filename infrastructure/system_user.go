package infrastructure

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/FEATO-org/support-feato-system/db/sqlc"
	"github.com/FEATO-org/support-feato-system/domain/model"
	"github.com/FEATO-org/support-feato-system/domain/repository"
)

type SystemUserRepository struct {
	db *sql.DB
}

// Create implements repository.SystemUserRepository.
func (su *SystemUserRepository) Create(ctx context.Context, systemUser *model.SystemUser) (*model.SystemUser, error) {
	tx, err := su.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	queries := sqlc.New(tx)

	result, err := queries.CreateSystemUser(ctx, systemUser.DiscordID)
	if err != nil {
		return nil, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}
	// Guildsの参照先も分離し、コミット前には入力へ採番結果を反映しない。
	pending, err := model.NewSystemUser(id, systemUser.DiscordID, slices.Clone(systemUser.Guilds))
	if err != nil {
		return nil, err
	}

	for i := range pending.Guilds {
		guild := &pending.Guilds[i]
		// Botの接続設定では日時をtime.Timeに変換しないため、登録に必要な列だけを取得する。
		stored, err := queries.FindRegistrationGuild(ctx, guild.DiscordID)
		if errors.Is(err, sql.ErrNoRows) {
			stored.Name = guild.Name
			stored.DiscordID = guild.DiscordID
			stored.SheetID = sql.NullString{String: guild.SheetID, Valid: guild.SheetID != ""}
			created, err := queries.CreateGuild(ctx, sqlc.CreateGuildParams{
				Name:      stored.Name,
				DiscordID: stored.DiscordID,
				SheetID:   stored.SheetID,
			})
			if err != nil {
				return nil, err
			}

			stored.ID, err = created.LastInsertId()
			if err != nil {
				return nil, err
			}
		} else if err != nil {
			return nil, err
		}

		err = guild.Set(stored.ID, stored.Name, stored.DiscordID, stored.SheetID.String)
		if err != nil {
			return nil, err
		}

		_, err = queries.CreateSystemUserGuild(ctx, sqlc.CreateSystemUserGuildParams{
			SystemUserID: pending.Id,
			GuildID:      guild.Id,
		})
		if err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	*systemUser = *pending
	return systemUser, nil
}

func NewSystemUserRepository(db *sql.DB) repository.SystemUserRepository {
	return &SystemUserRepository{db: db}
}
