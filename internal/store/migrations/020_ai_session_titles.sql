-- 会话标题：首轮问答后由模型起一个短标题，覆盖列表里展示的首条提问。
CREATE TABLE ai_chat_session_titles (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id TEXT NOT NULL,
    title TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, session_id)
);
