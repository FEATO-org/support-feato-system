package interfaces

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"time"
)

// racingDBPromptStore atomically binds a confirmation to the first interaction.
// Replaying that interaction is allowed so finance's own idempotency can recover
// a committed transaction whose Discord response was lost.
type racingDBPromptStore struct{ db *sql.DB }

type racingPromptData struct {
	Action, Race, Alias            string
	Horse, Odds                    int
	Amount, Ticket, Cursor         int64
	Kind, OddsVersion, RuleVersion string
	Selection                      []int
	Tickets                        []int64
}

func (s *racingDBPromptStore) add(p racingPrompt, now time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.addContext(ctx, p, now)
}
func (s *racingDBPromptStore) addContext(ctx context.Context, p racingPrompt, now time.Time) (string, error) {
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	id := racingPromptPrefix + base64.RawURLEncoding.EncodeToString(random[:])
	data, err := json.Marshal(racingPromptData{Action: p.action, Race: p.race, Alias: p.alias, Horse: p.horse, Odds: p.odds, Amount: p.amount, Ticket: p.ticket, Cursor: p.cursor, Kind: p.kind, OddsVersion: p.oddsVersion, RuleVersion: p.ruleVersion, Selection: p.selection, Tickets: p.tickets})
	if err != nil {
		return "", err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO racing_discord_prompts (id, guild_id, channel_id, user_id, payload, expires_us) VALUES (?, ?, ?, ?, ?, CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6)) * 1000000 AS UNSIGNED) + 120000000)`, id, p.actor.Guild, p.actor.Channel, p.actor.User, data)
	if err != nil {
		return "", err
	}
	// Bounded opportunistic cleanup keeps short-lived confirmations from growing
	// without requiring a separate maintenance worker.
	_, _ = s.db.ExecContext(ctx, `DELETE FROM racing_discord_prompts WHERE expires_us <= CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6)) * 1000000 AS UNSIGNED) LIMIT 100`)
	return id, nil
}

func (s *racingDBPromptStore) claim(id string, actor racingActor, req string, now time.Time) (racingPrompt, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.claimContext(ctx, id, actor, req, now)
}
func (s *racingDBPromptStore) claimContext(ctx context.Context, id string, actor racingActor, req string, now time.Time) (racingPrompt, error) {
	if req == "" {
		return racingPrompt{}, errRacingPrompt
	}
	// 旧同意・旧参加・旧ランキング操作は claim 自体を行わず、既に取得済みの再送も下で拒否する。
	const currentPrompt = ` AND JSON_UNQUOTE(JSON_EXTRACT(payload,'$.Action')) NOT IN ('ranking','join','page:fgb-ranking')`
	result, err := s.db.ExecContext(ctx, `UPDATE racing_discord_prompts SET interaction_id = ?
        WHERE id = ? AND guild_id = ? AND channel_id = ? AND user_id = ?
          AND expires_us > CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6)) * 1000000 AS UNSIGNED)
          AND (interaction_id IS NULL OR interaction_id = ?)`+currentPrompt, req, id, actor.Guild, actor.Channel, actor.User, req)
	if err != nil {
		return racingPrompt{}, err
	}
	// MySQL can report zero changed rows when the same interaction is replayed;
	// the SELECT below performs the complete authorization check in either case.
	_ = result
	var raw []byte
	var expires int64
	err = s.db.QueryRowContext(ctx, `SELECT payload, expires_us FROM racing_discord_prompts WHERE id = ? AND guild_id = ? AND channel_id = ? AND user_id = ? AND interaction_id = ? AND expires_us > CAST(UNIX_TIMESTAMP(CURRENT_TIMESTAMP(6)) * 1000000 AS UNSIGNED)`+currentPrompt, id, actor.Guild, actor.Channel, actor.User, req).Scan(&raw, &expires)
	if err == sql.ErrNoRows {
		return racingPrompt{}, errRacingPrompt
	}
	if err != nil {
		return racingPrompt{}, err
	}
	var d racingPromptData
	if err := json.Unmarshal(raw, &d); err != nil {
		return racingPrompt{}, err
	}
	return racingPrompt{actor: actor, expires: time.UnixMicro(expires), action: d.Action, race: d.Race, alias: d.Alias, horse: d.Horse, odds: d.Odds, amount: d.Amount, ticket: d.Ticket, cursor: d.Cursor, kind: d.Kind, oddsVersion: d.OddsVersion, ruleVersion: d.RuleVersion, selection: d.Selection, tickets: d.Tickets, interaction: req}, nil
}
