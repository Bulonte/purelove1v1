CREATE DATABASE IF NOT EXISTS jianzhi
  CHARACTER SET utf8mb4
  COLLATE utf8mb4_0900_ai_ci;
USE jianzhi;

CREATE TABLE IF NOT EXISTS users (
  id CHAR(36) PRIMARY KEY,
  username VARCHAR(32) NOT NULL UNIQUE,
  display_name VARCHAR(40) NOT NULL,
  password_hash VARCHAR(100) NOT NULL,
  adult_confirmed_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS sessions (
  id CHAR(36) PRIMARY KEY,
  user_id CHAR(36) NOT NULL,
  token_hash CHAR(64) NOT NULL UNIQUE,
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_sessions_user (user_id),
  INDEX idx_sessions_expiry (expires_at),
  CONSTRAINT fk_sessions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS profiles (
  user_id CHAR(36) PRIMARY KEY,
  preferences JSON NOT NULL,
  note_inputs JSON NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  CONSTRAINT fk_profiles_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS stories (
  id CHAR(36) PRIMARY KEY,
  author_id CHAR(36) NOT NULL,
  prompt_index TINYINT UNSIGNED NOT NULL,
  title VARCHAR(120) NOT NULL,
  body TEXT NOT NULL,
  alias ENUM('匿名来信','昵称') NOT NULL DEFAULT '匿名来信',
  deleted_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_stories_created (deleted_at, created_at),
  INDEX idx_stories_author (author_id, created_at),
  CONSTRAINT fk_stories_author FOREIGN KEY (author_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS responses (
  id CHAR(36) PRIMARY KEY,
  story_id CHAR(36) NOT NULL,
  user_id CHAR(36) NOT NULL,
  quote VARCHAR(500) NOT NULL DEFAULT '',
  body TEXT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uq_response_story_user (story_id, user_id),
  INDEX idx_responses_user (user_id, created_at),
  CONSTRAINT fk_responses_story FOREIGN KEY (story_id) REFERENCES stories(id) ON DELETE CASCADE,
  CONSTRAINT fk_responses_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS reactions (
  user_id CHAR(36) NOT NULL,
  story_id CHAR(36) NOT NULL,
  type ENUM('saved','understood') NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (user_id, story_id, type),
  CONSTRAINT fk_reactions_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE,
  CONSTRAINT fk_reactions_story FOREIGN KEY (story_id) REFERENCES stories(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS connections (
  id CHAR(36) PRIMARY KEY,
  user_a CHAR(36) NOT NULL,
  user_b CHAR(36) NOT NULL,
  source_story_id CHAR(36) NULL,
  source_story_title VARCHAR(120) NOT NULL,
  inviter_id CHAR(36) NOT NULL,
  invitee_id CHAR(36) NOT NULL,
  invitation TEXT NOT NULL,
  status ENUM('invited','negotiating','active','declined','ended') NOT NULL DEFAULT 'invited',
  active_version INT UNSIGNED NULL,
  proposed_version INT UNSIGNED NULL,
  pair_active_guard TINYINT GENERATED ALWAYS AS (CASE WHEN status IN ('invited','negotiating','active') THEN 1 ELSE NULL END) STORED,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  ended_at DATETIME(3) NULL,
  end_reason VARCHAR(40) NULL,
  ended_by CHAR(36) NULL,
  CHECK (user_a < user_b),
  CHECK (inviter_id IN (user_a,user_b) AND invitee_id IN (user_a,user_b) AND inviter_id <> invitee_id),
  UNIQUE KEY uq_connection_active_pair (user_a, user_b, pair_active_guard),
  INDEX idx_connections_invitee (invitee_id, status),
  INDEX idx_connections_user_a (user_a, status),
  INDEX idx_connections_user_b (user_b, status),
  CONSTRAINT fk_connections_a FOREIGN KEY (user_a) REFERENCES users(id) ON DELETE CASCADE,
  CONSTRAINT fk_connections_b FOREIGN KEY (user_b) REFERENCES users(id) ON DELETE CASCADE,
  CONSTRAINT fk_connections_inviter FOREIGN KEY (inviter_id) REFERENCES users(id),
  CONSTRAINT fk_connections_invitee FOREIGN KEY (invitee_id) REFERENCES users(id),
  CONSTRAINT fk_connections_story FOREIGN KEY (source_story_id) REFERENCES stories(id) ON DELETE SET NULL
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS agreements (
  connection_id CHAR(36) NOT NULL,
  version INT UNSIGNED NOT NULL,
  terms JSON NOT NULL,
  proposed_by CHAR(36) NOT NULL,
  confirmed_by_a_at DATETIME(3) NULL,
  confirmed_by_b_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (connection_id, version),
  CONSTRAINT fk_agreements_connection FOREIGN KEY (connection_id) REFERENCES connections(id) ON DELETE CASCADE,
  CONSTRAINT fk_agreements_proposer FOREIGN KEY (proposed_by) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS messages (
  id CHAR(36) PRIMARY KEY,
  connection_id CHAR(36) NOT NULL,
  sender_id CHAR(36) NOT NULL,
  body TEXT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_messages_connection (connection_id, created_at),
  CONSTRAINT fk_messages_connection FOREIGN KEY (connection_id) REFERENCES connections(id) ON DELETE CASCADE,
  CONSTRAINT fk_messages_sender FOREIGN KEY (sender_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS notes (
  user_id CHAR(36) PRIMARY KEY,
  body TEXT NOT NULL,
  version INT UNSIGNED NOT NULL DEFAULT 1,
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  CONSTRAINT fk_notes_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS note_shares (
  id CHAR(36) PRIMARY KEY,
  connection_id CHAR(36) NOT NULL,
  user_id CHAR(36) NOT NULL,
  body TEXT NOT NULL,
  note_version INT UNSIGNED NOT NULL,
  revoked_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uq_note_share_version (connection_id, user_id, note_version),
  CONSTRAINT fk_note_shares_connection FOREIGN KEY (connection_id) REFERENCES connections(id) ON DELETE CASCADE,
  CONSTRAINT fk_note_shares_user FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS blocks (
  owner_id CHAR(36) NOT NULL,
  target_id CHAR(36) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  PRIMARY KEY (owner_id, target_id),
  CHECK (owner_id <> target_id),
  CONSTRAINT fk_blocks_owner FOREIGN KEY (owner_id) REFERENCES users(id) ON DELETE CASCADE,
  CONSTRAINT fk_blocks_target FOREIGN KEY (target_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;

CREATE TABLE IF NOT EXISTS reports (
  id CHAR(36) PRIMARY KEY,
  reporter_id CHAR(36) NOT NULL,
  target_type ENUM('story','response','connection','user','message') NOT NULL,
  target_id CHAR(36) NOT NULL,
  reason ENUM('harassment','threat','self-harm','minor','privacy','other') NOT NULL,
  status ENUM('pending','reviewed','closed') NOT NULL DEFAULT 'pending',
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_reports_status (status, created_at),
  CONSTRAINT fk_reports_reporter FOREIGN KEY (reporter_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB;
