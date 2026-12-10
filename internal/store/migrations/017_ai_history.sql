-- Persisted agent conversations. A session can be reopened from another
-- page load without trusting client-side history, and the agent only replays
-- turns recorded under the current consent version.
CREATE TABLE ai_chat_turns (
    seq INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    question TEXT NOT NULL,
    reply TEXT NOT NULL,
    sources TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(sources)),
    consent_version INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE (user_id, session_id, message_id)
);

CREATE INDEX ai_chat_turns_session ON ai_chat_turns (user_id, session_id, seq);
