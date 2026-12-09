CREATE TABLE bingyan_bindings (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    generation TEXT NOT NULL,
    key_cipher BLOB NOT NULL,
    key_version INTEGER NOT NULL DEFAULT 1,
    key_masked TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('connected', 'expired')),
    updated_at INTEGER NOT NULL,
    UNIQUE (user_id, generation)
);

CREATE TABLE bingyan_cache (
    user_id INTEGER NOT NULL,
    generation TEXT NOT NULL,
    request_key TEXT NOT NULL,
    payload BLOB NOT NULL,
    fetched_at INTEGER NOT NULL,
    fresh_until INTEGER NOT NULL,
    stale_until INTEGER NOT NULL,
    PRIMARY KEY (user_id, generation, request_key),
    FOREIGN KEY (user_id, generation) REFERENCES bingyan_bindings(user_id, generation) ON DELETE CASCADE
);

CREATE TABLE bingyan_course_refs (
    user_id INTEGER NOT NULL,
    generation TEXT NOT NULL,
    course_id TEXT NOT NULL,
    name TEXT NOT NULL,
    teacher TEXT NOT NULL,
    term TEXT NOT NULL,
    PRIMARY KEY (user_id, generation, course_id, term),
    FOREIGN KEY (user_id, generation) REFERENCES bingyan_bindings(user_id, generation) ON DELETE CASCADE
);

CREATE TABLE bingyan_backoffs (
    user_id INTEGER NOT NULL,
    generation TEXT NOT NULL,
    route TEXT NOT NULL,
    retry_until INTEGER NOT NULL,
    PRIMARY KEY (user_id, generation, route),
    FOREIGN KEY (user_id, generation) REFERENCES bingyan_bindings(user_id, generation) ON DELETE CASCADE
);

CREATE TABLE course_credit_confirmations (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    value REAL NOT NULL CHECK (value BETWEEN 0.5 AND 10),
    source TEXT NOT NULL CHECK (source IN ('transcript', 'curriculum', 'catalog', 'user')),
    confirmed_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, course_id)
);
