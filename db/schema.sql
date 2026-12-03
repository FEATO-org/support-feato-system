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

CREATE TABLE racing_schedules (
  week_start DATE PRIMARY KEY,
  master_id TINYINT NOT NULL,
  generation_version VARCHAR(32) NOT NULL,
  generation_seed BIGINT NOT NULL,
  snapshot LONGTEXT CHARACTER SET utf8mb4 COLLATE utf8mb4_bin NOT NULL CHECK (JSON_VALID(snapshot)),
  created_at DATETIME(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
  CONSTRAINT fk_racing_schedules_to_master FOREIGN KEY (master_id) REFERENCES racing_master(id)
) ENGINE=InnoDB;
