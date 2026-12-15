CREATE TABLE guilds (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  name TEXT NOT NULL,
  discord_id TEXT NOT NULL,
  sheet_id TEXT,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
);
CREATE TABLE system_users (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  discord_id TEXT UNIQUE NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6)
);
CREATE TABLE system_user_guilds (
  system_user_id BIGINT NOT NULL,
  guild_id BIGINT NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_system_user_guilds_to_system_users FOREIGN KEY(system_user_id) REFERENCES system_users(id),
  CONSTRAINT fk_system_user_guilds_to_guilds FOREIGN KEY(guild_id) REFERENCES guilds(id),
  PRIMARY KEY(system_user_id, guild_id)
);
CREATE TABLE tokens (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  system_user_id BIGINT,
  guild_id BIGINT,
  access_token TEXT NOT NULL,
  token_type TEXT NOT NULL,
  refresh_token TEXT NOT NULL,
  expiry DATETIME(6) NOT NULL,
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  updated_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6) ON UPDATE CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_token_to_system_user FOREIGN KEY (system_user_id) REFERENCES system_users(id),
  CONSTRAINT fk_token_to_guilds FOREIGN KEY (guild_id) REFERENCES guilds(id)
);

CREATE TABLE racing_master (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  generation_version VARCHAR(32) NOT NULL,
  generation_seed BIGINT NOT NULL,
  snapshot LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(snapshot)),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6)
) ENGINE=InnoDB;

CREATE TABLE racing_owner_state (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  revision BIGINT NOT NULL CHECK (revision > 0),
  next_owner_id INT NOT NULL CHECK (next_owner_id > 1),
  bound_us BIGINT NOT NULL CHECK (bound_us >= 0),
  legacy_through VARCHAR(13) CHARACTER SET ascii COLLATE ascii_bin NOT NULL
) ENGINE=InnoDB;

CREATE TABLE racing_owners (
  owner_id INT PRIMARY KEY,
  kind VARCHAR(8) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK ((owner_id = 1 AND kind = 'system') OR (owner_id > 1 AND kind = 'npc')),
  display_name VARCHAR(24) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  crown VARCHAR(9) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  placement VARCHAR(8) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK ((crown = '' AND placement = '') OR (crown <> '' AND placement IN ('prefix','suffix'))),
  revision BIGINT NOT NULL CHECK (revision > 0),
  created_us BIGINT NOT NULL CHECK (created_us > 0),
  updated_us BIGINT NOT NULL CHECK (updated_us >= created_us),
  UNIQUE KEY uq_racing_owner_name (display_name)
) ENGINE=InnoDB;

CREATE TABLE racing_horse_ownerships (
  ownership_id BIGINT PRIMARY KEY AUTO_INCREMENT,
  horse_id INT NOT NULL CHECK (horse_id > 0),
  owner_id INT NOT NULL,
  valid_from_us BIGINT NOT NULL CHECK (valid_from_us > 0),
  valid_to_us BIGINT NOT NULL DEFAULT 0,
  active TINYINT NULL CHECK ((valid_to_us = 0 AND active IS NOT NULL AND active = 1) OR (valid_to_us > valid_from_us AND active IS NULL)),
  UNIQUE KEY uq_racing_owner_current (horse_id, active),
  UNIQUE KEY uq_racing_owner_period (horse_id, valid_from_us),
  UNIQUE KEY uq_racing_owner_binding (ownership_id, horse_id, owner_id),
  CONSTRAINT fk_racing_ownership_owner FOREIGN KEY (owner_id) REFERENCES racing_owners(owner_id)
) ENGINE=InnoDB;

CREATE TABLE racing_schedules (
  week_start DATE PRIMARY KEY,
  master_id TINYINT NOT NULL,
  generation_version VARCHAR(32) NOT NULL,
  generation_seed BIGINT NOT NULL,
  snapshot LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(snapshot)),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_racing_schedules_to_master FOREIGN KEY (master_id) REFERENCES racing_master(id)
) ENGINE=InnoDB;

-- 予想用の生成履歴。通常開催、金融、通知の外部キーにはしない。
CREATE TABLE racing_backfill_batches (
  id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  first_week DATE NOT NULL,
  before_week DATE NOT NULL CHECK (first_week < before_week),
  generation_seed BIGINT NOT NULL,
  master_snapshot LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(master_snapshot)),
  manifest LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(manifest)),
  generated_us BIGINT NOT NULL,
  imported_us BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

CREATE TABLE racing_backfill_weeks (
  week_start DATE PRIMARY KEY,
  batch_id CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  snapshot LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(snapshot)),
  CONSTRAINT fk_racing_backfill_batch FOREIGN KEY (batch_id) REFERENCES racing_backfill_batches(id)
) ENGINE=InnoDB;

CREATE TABLE racing_backfill_races (
  id VARCHAR(80) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  week_start DATE NOT NULL,
  slot SMALLINT NOT NULL CHECK (slot > 0),
  started_us BIGINT NOT NULL UNIQUE,
  frozen LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(frozen)),
  result LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(result)),
  input_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  result_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  UNIQUE KEY uq_racing_backfill_slot (week_start, slot),
  CONSTRAINT fk_racing_backfill_week FOREIGN KEY (week_start) REFERENCES racing_backfill_weeks(week_start)
) ENGINE=InnoDB;

CREATE TABLE fgb_accounts (
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  available BIGINT NOT NULL CHECK (available >= 0),
  held BIGINT NOT NULL CHECK (held >= 0 AND available <= 9223372036854775807 - held),
  debt BIGINT NOT NULL CHECK (debt >= 0),
  opened_us BIGINT NOT NULL,
  joined_us BIGINT NOT NULL,
  last_purchase_us BIGINT NOT NULL,
  joined BOOLEAN NOT NULL,
  consent_version VARCHAR(32) NOT NULL,
  desired_role BOOLEAN NOT NULL,
  consecutive_weeks BIGINT NOT NULL CHECK (consecutive_weeks >= 0),
  maximum_weeks BIGINT NOT NULL CHECK (maximum_weeks >= consecutive_weeks),
  total_weeks BIGINT NOT NULL CHECK (total_weeks >= maximum_weeks),
  granted_count BIGINT NOT NULL CHECK (granted_count >= 0),
  escaped_count BIGINT NOT NULL CHECK (escaped_count >= 0),
  last_settlement_week CHAR(10) NOT NULL
) ENGINE=InnoDB;

CREATE TABLE racing_finance_races (
  id CHAR(13) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  week_start DATE NOT NULL,
  slot TINYINT NOT NULL CHECK (slot BETWEEN 1 AND 14),
  scheduled_us BIGINT NOT NULL,
  opened_us BIGINT NOT NULL DEFAULT 0,
  result_ready_us BIGINT NOT NULL DEFAULT 0,
  pre_activation_skip BOOLEAN NOT NULL DEFAULT FALSE,
  actual_start_us BIGINT NOT NULL,
  settled_us BIGINT NOT NULL,
  state VARCHAR(20) NOT NULL CHECK (state IN ('BettingOpen','BettingClosed','Running','ResultConfirmed','Settled','Cancelled','Refunded')),
  schedule_version VARCHAR(32) NOT NULL,
  frozen LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin CHECK (JSON_VALID(frozen)),
  result LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin CHECK (JSON_VALID(result)),
  result_id VARCHAR(22) CHARACTER SET ascii COLLATE ascii_bin UNIQUE,
  cancellation_reason VARCHAR(512) NOT NULL,
  UNIQUE KEY uq_finance_race_slot (week_start, slot),
  KEY ix_finance_actual_start (actual_start_us),
  KEY ix_finance_scheduled (scheduled_us, id),
  CONSTRAINT fk_finance_race_week FOREIGN KEY (week_start) REFERENCES racing_schedules(week_start)
) ENGINE=InnoDB;

CREATE TABLE racing_race_owners (
  race_id CHAR(13) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  stage VARCHAR(8) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (stage IN ('open','start')),
  horse_id INT NOT NULL,
  owner_id INT NOT NULL,
  ownership_id BIGINT NOT NULL,
  display_name VARCHAR(24) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  frozen_us BIGINT NOT NULL CHECK (frozen_us > 0),
  PRIMARY KEY (race_id, stage, horse_id),
  CONSTRAINT fk_racing_snapshot_race FOREIGN KEY (race_id) REFERENCES racing_finance_races(id),
  CONSTRAINT fk_racing_snapshot_period FOREIGN KEY (ownership_id, horse_id, owner_id) REFERENCES racing_horse_ownerships(ownership_id, horse_id, owner_id)
) ENGINE=InnoDB;

CREATE TABLE racing_standard_sales (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  multi_win BOOLEAN NOT NULL DEFAULT FALSE,
  place_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  quinella_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  exacta_enabled BOOLEAN NOT NULL DEFAULT FALSE,
  profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  profile_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT ''
) ENGINE=InnoDB;

CREATE TABLE racing_standard_profile_approvals (
  profile_id VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  profile_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  interaction_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  approved_us BIGINT NOT NULL,
  PRIMARY KEY (profile_id, profile_digest),
  UNIQUE KEY uq_racing_profile_approval_interaction (interaction_id)
) ENGINE=InnoDB;

CREATE TABLE racing_tickets (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  race_id CHAR(13) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  horse_id INT NULL CHECK (horse_id IS NULL OR horse_id > 0),
  ticket_kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL CHECK (ticket_kind IN ('win','place','quinella','exacta')),
  selection LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(selection)),
  selection_key VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  odds_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  rule_version VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  odds_tenths SMALLINT NOT NULL CHECK (odds_tenths BETWEEN 10 AND 10000),
  stake BIGINT NOT NULL CHECK (stake BETWEEN 10 AND 1000 AND stake % 10 = 0),
  ticket_state VARCHAR(12) NOT NULL CHECK (ticket_state IN ('open','cancelled','replaced','lost','won','refunded')),
  active TINYINT NULL CHECK ((ticket_state = 'open' AND active IS NOT NULL AND active = 1) OR (ticket_state <> 'open' AND active IS NULL)),
  payout BIGINT NOT NULL CHECK (payout >= 0),
  result_id VARCHAR(22) CHARACTER SET ascii COLLATE ascii_bin,
  created_us BIGINT NOT NULL,
  UNIQUE KEY uq_racing_ticket_selection_active (race_id, discord_id, ticket_kind, selection_key, active),
  KEY ix_racing_ticket_race (race_id, active, id),
  KEY ix_racing_ticket_owner (discord_id, id),
  CONSTRAINT fk_racing_ticket_race FOREIGN KEY (race_id) REFERENCES racing_finance_races(id),
  CONSTRAINT fk_racing_ticket_account FOREIGN KEY (discord_id) REFERENCES fgb_accounts(discord_id),
  CONSTRAINT fk_racing_ticket_result FOREIGN KEY (result_id) REFERENCES racing_finance_races(result_id)
) ENGINE=InnoDB;

CREATE TABLE fgb_receipts (
  operation_key VARCHAR(95) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  response LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(response)),
  created_us BIGINT NOT NULL
) ENGINE=InnoDB;

CREATE TABLE fgb_ledger (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  kind VARCHAR(12) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  reference_id VARCHAR(95) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  reason VARCHAR(512) NOT NULL,
  actor VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  available_delta BIGINT NOT NULL,
  held_delta BIGINT NOT NULL,
  debt_delta BIGINT NOT NULL,
  available_before BIGINT NOT NULL,
  held_before BIGINT NOT NULL,
  debt_before BIGINT NOT NULL,
  available_after BIGINT NOT NULL,
  held_after BIGINT NOT NULL,
  debt_after BIGINT NOT NULL,
  created_us BIGINT NOT NULL,
  UNIQUE KEY uq_fgb_ledger_event (kind, reference_id),
  KEY ix_fgb_ledger_account (discord_id, id),
  KEY ix_fgb_ledger_time (created_us, id),
  CONSTRAINT fk_fgb_ledger_account FOREIGN KEY (discord_id) REFERENCES fgb_accounts(discord_id)
) ENGINE=InnoDB;

CREATE TABLE fgb_ranking_consents (
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  alias VARCHAR(24) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL UNIQUE,
  granted_us BIGINT NOT NULL,
  CONSTRAINT fk_fgb_ranking_account FOREIGN KEY (discord_id) REFERENCES fgb_accounts(discord_id)
) ENGINE=InnoDB;

CREATE TABLE racing_operations (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  first_week DATE NOT NULL,
  first_slot TINYINT NOT NULL DEFAULT 1 CHECK (first_slot BETWEEN 1 AND 14),
  activated_us BIGINT NOT NULL,
  activated_by VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  suspended_us BIGINT NOT NULL DEFAULT 0,
  loans_not_before_us BIGINT NOT NULL DEFAULT 0,
  fault_reason VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  faulted_us BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

CREATE TABLE racing_management_lock (
  id TINYINT PRIMARY KEY CHECK (id = 1)
) ENGINE=InnoDB;

CREATE TABLE racing_settings (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  channel_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  role_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  notifications BOOLEAN NOT NULL,
  role_sync BOOLEAN NOT NULL,
  revision BIGINT NOT NULL,
  notification_since_us BIGINT NOT NULL DEFAULT 0,
  updated_us BIGINT NOT NULL
) ENGINE=InnoDB;

CREATE TABLE racing_management_audit (
  id BIGINT PRIMARY KEY AUTO_INCREMENT,
  interaction_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin UNIQUE,
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  operation VARCHAR(24) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  before_state LONGTEXT NOT NULL CHECK (JSON_VALID(before_state)),
  after_state LONGTEXT NOT NULL CHECK (JSON_VALID(after_state)),
  created_us BIGINT NOT NULL
) ENGINE=InnoDB;

CREATE TABLE racing_delivery_jobs (
  job_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  kind VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  destination VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `status` VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  attempts INT NOT NULL DEFAULT 0,
  due_us BIGINT NOT NULL DEFAULT 0,
  lease_token CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  lease_until_us BIGINT NOT NULL DEFAULT 0,
  message_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  stage INT NOT NULL DEFAULT 0,
  send_uncertain BOOLEAN NOT NULL DEFAULT FALSE,
  published_us BIGINT NOT NULL DEFAULT 0,
  last_error VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  created_us BIGINT NOT NULL,
  updated_us BIGINT NOT NULL,
  KEY ix_racing_delivery_due (`status`, due_us, lease_until_us)
) ENGINE=InnoDB;

CREATE TABLE racing_pnl_settings (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  enabled_since_us BIGINT NOT NULL DEFAULT 0,
  updated_us BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

CREATE TABLE racing_dm_settings (
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  enabled_since_us BIGINT NOT NULL DEFAULT 0,
  updated_us BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

CREATE TABLE racing_dm_control (
  id TINYINT PRIMARY KEY CHECK (id = 1),
  enabled BOOLEAN NOT NULL DEFAULT FALSE,
  updated_us BIGINT NOT NULL DEFAULT 0
) ENGINE=InnoDB;

CREATE TABLE racing_dm_delivery_jobs (
  race_id CHAR(13) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  `status` VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  attempts INT NOT NULL DEFAULT 0,
  due_us BIGINT NOT NULL DEFAULT 0,
  lease_token CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  lease_until_us BIGINT NOT NULL DEFAULT 0,
  channel_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  message_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  send_uncertain BOOLEAN NOT NULL DEFAULT FALSE,
  last_error VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  created_us BIGINT NOT NULL,
  updated_us BIGINT NOT NULL,
  PRIMARY KEY (race_id, discord_id),
  KEY ix_racing_dm_due (`status`, due_us, lease_until_us)
) ENGINE=InnoDB;

CREATE TABLE racing_pnl_delivery_pages (
  job_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  root_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  page_no INT NOT NULL,
  page_count INT NOT NULL,
  content TEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL,
  UNIQUE KEY uq_racing_pnl_page (root_key, page_no)
) ENGINE=InnoDB;

-- Short-lived, actor-bound Discord confirmations; interaction_id is claimed atomically.
CREATE TABLE racing_discord_prompts (
  id VARBINARY(100) NOT NULL PRIMARY KEY,
  guild_id VARCHAR(32) NOT NULL,
  channel_id VARCHAR(32) NOT NULL,
  user_id VARCHAR(32) NOT NULL,
  payload TEXT NOT NULL,
  expires_us BIGINT NOT NULL,
  interaction_id VARCHAR(32) NULL,
  KEY racing_discord_prompts_expires (expires_us)
);

-- Administrative jobs retain the interaction as the idempotency key. A lease
-- can be reclaimed because all supported job operations are idempotent.
CREATE TABLE racing_admin_jobs (
  interaction_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  kind VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  subject VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  seed BIGINT NOT NULL,
  `status` VARCHAR(16) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  lease_token CHAR(32) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  lease_until_us BIGINT NOT NULL DEFAULT 0,
  result VARCHAR(512) NOT NULL DEFAULT '',
  created_us BIGINT NOT NULL,
  updated_us BIGINT NOT NULL,
  KEY ix_racing_admin_job_due (`status`, lease_until_us)
) ENGINE=InnoDB;

CREATE TABLE racing_weekly_role_transitions (
  event_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  week_start DATE NOT NULL,
  discord_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  before_desired BOOLEAN NOT NULL,
  after_desired BOOLEAN NOT NULL,
  before_weeks BIGINT NOT NULL,
  after_weeks BIGINT NOT NULL,
  kind VARCHAR(24) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  created_us BIGINT NOT NULL,
  KEY ix_weekly_role_transitions_week (week_start, discord_id)
) ENGINE=InnoDB;

CREATE TABLE racing_admin_confirmations (
  token VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  guild_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  channel_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  actor_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  payload TEXT NOT NULL,
  expires_us BIGINT NOT NULL,
  interaction_id VARCHAR(20) CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
  KEY ix_racing_admin_confirm_expiry (expires_us)
) ENGINE=InnoDB;

CREATE TABLE racing_weekly_delivery_pages (
  job_key VARCHAR(128) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  content TEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL
) ENGINE=InnoDB;
