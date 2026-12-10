ALTER TABLE users ADD COLUMN role TEXT NOT NULL DEFAULT 'student' CHECK (role IN ('student', 'operator', 'admin'));

CREATE TABLE revoked_tokens (
    token_hash BLOB PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at INTEGER NOT NULL
);

CREATE TABLE manual_courses (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    term TEXT NOT NULL,
    credits REAL NOT NULL CHECK (credits BETWEEN 0.5 AND 10),
    category TEXT NOT NULL,
    course_code TEXT NOT NULL,
    PRIMARY KEY (user_id, id)
);

CREATE TABLE course_preferences (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    difficulty TEXT NOT NULL CHECK (difficulty IN ('吃力', '正常', '轻松')),
    PRIMARY KEY (user_id, course_id)
);

CREATE TABLE schedule_events (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    content TEXT NOT NULL,
    date TEXT NOT NULL,
    period INTEGER NOT NULL CHECK (period BETWEEN 1 AND 20)
);
CREATE INDEX schedule_events_user_date ON schedule_events (user_id, date, period);

CREATE TABLE curriculum_memberships (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    curriculum_id TEXT NOT NULL REFERENCES academic_curricula(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    module_id TEXT NOT NULL,
    PRIMARY KEY (user_id, curriculum_id, course_id)
);

CREATE TABLE extracurricular_credits (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    curriculum_id TEXT NOT NULL REFERENCES academic_curricula(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    pool TEXT NOT NULL CHECK (pool IN ('required', 'elective')),
    credits REAL NOT NULL CHECK (credits BETWEEN 0.5 AND 20)
);

CREATE TABLE notifications (
    id TEXT PRIMARY KEY,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    event_id TEXT NOT NULL,
    version TEXT NOT NULL,
    target_id TEXT NOT NULL,
    title TEXT NOT NULL,
    due_date TEXT,
    created_at INTEGER NOT NULL,
    read_at INTEGER,
    UNIQUE (user_id, event_type, event_id, version)
);
CREATE INDEX notifications_user_time ON notifications (user_id, created_at DESC, id DESC);

CREATE TABLE notification_preferences (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    event_type TEXT NOT NULL,
    enabled INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    PRIMARY KEY (user_id, event_type)
);

CREATE TABLE hidden_recommendations (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    PRIMARY KEY (user_id, id)
);

CREATE TABLE competition_leads (
    id TEXT PRIMARY KEY,
    user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    kind TEXT NOT NULL CHECK (kind IN ('new', 'correction')),
    title TEXT NOT NULL,
    url TEXT NOT NULL,
    description TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'reviewing', 'resolved', 'rejected')),
    reply TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
);
