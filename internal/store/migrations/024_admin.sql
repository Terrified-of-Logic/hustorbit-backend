ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0 CHECK (disabled IN (0, 1));
ALTER TABLE users ADD COLUMN access_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN last_login_at INTEGER;

CREATE INDEX users_created_at ON users(created_at DESC, id DESC);
CREATE INDEX competition_favorites_time ON competition_favorites(created_at);
CREATE INDEX ai_chat_turns_time ON ai_chat_turns(created_at);
