ALTER TABLE users ADD COLUMN account_key TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN created_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN legacy_credentials INTEGER NOT NULL DEFAULT 0;
UPDATE users
SET account_key = 'acc_' || lower(hex(randomblob(16))),
    created_at = unixepoch(),
    legacy_credentials = 1;

CREATE UNIQUE INDEX users_account_key ON users(account_key);
CREATE UNIQUE INDEX users_nickname ON users(username COLLATE NOCASE);

CREATE TABLE student_profile_revisions (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    snapshot TEXT NOT NULL CHECK (json_valid(snapshot)),
    saved_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, version)
);

CREATE TRIGGER student_profile_save_revision BEFORE UPDATE ON student_profiles
BEGIN
    INSERT INTO student_profile_revisions (user_id, version, snapshot, saved_at)
    VALUES (
        OLD.user_id,
        OLD.version,
        json_object(
            'department', OLD.department,
            'major', OLD.major,
            'entry_year', OLD.entry_year,
            'grade_override', OLD.grade_override,
            'target_recommendation_year', OLD.target_recommendation_year,
            'preferences', json(OLD.preferences_json)
        ),
        OLD.updated_at
    );
END;
