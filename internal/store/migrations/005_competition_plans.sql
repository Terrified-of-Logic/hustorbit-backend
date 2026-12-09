CREATE TABLE competition_favorites (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    edition_id TEXT NOT NULL REFERENCES competition_editions(edition_id),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, edition_id)
);

CREATE TABLE competition_plans (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    edition_id TEXT NOT NULL,
    acknowledged_version INTEGER NOT NULL,
    tasks TEXT NOT NULL CHECK (json_valid(tasks) AND json_type(tasks) = 'array'),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, edition_id),
    FOREIGN KEY (edition_id, acknowledged_version) REFERENCES competition_edition_versions(edition_id, version)
);
