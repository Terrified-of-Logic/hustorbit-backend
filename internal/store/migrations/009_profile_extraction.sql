ALTER TABLE ai_consent ADD COLUMN extract_profile INTEGER NOT NULL DEFAULT 0 CHECK (extract_profile IN (0, 1));
ALTER TABLE student_profiles ADD COLUMN field_meta_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(field_meta_json));

DROP TRIGGER student_profile_save_revision;
CREATE TRIGGER student_profile_save_revision BEFORE UPDATE ON student_profiles
BEGIN
    INSERT INTO student_profile_revisions (user_id, version, snapshot, saved_at)
    VALUES (
        OLD.user_id, OLD.version,
        json_object(
            'department', OLD.department, 'major', OLD.major, 'entry_year', OLD.entry_year,
            'grade_override', OLD.grade_override, 'target_recommendation_year', OLD.target_recommendation_year,
            'preferences', json(OLD.preferences_json), 'field_meta', json(OLD.field_meta_json)
        ),
        OLD.updated_at
    );
END;

CREATE TABLE profile_extraction_jobs (
    id TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    message TEXT,
    base_profile_version INTEGER NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('pending', 'running', 'done', 'failed')),
    attempts INTEGER NOT NULL DEFAULT 0,
    available_at INTEGER NOT NULL,
    lease_until INTEGER NOT NULL DEFAULT 0,
    UNIQUE (user_id, message_id),
    CHECK ((status IN ('pending', 'running') AND message IS NOT NULL) OR
           (status IN ('done', 'failed') AND message IS NULL))
);
CREATE INDEX profile_extraction_ready ON profile_extraction_jobs(status, available_at, lease_until);
CREATE INDEX profile_extraction_session ON profile_extraction_jobs(user_id, session_id);

CREATE TABLE profile_candidates (
    id TEXT PRIMARY KEY NOT NULL,
    job_id TEXT NOT NULL REFERENCES profile_extraction_jobs(id) ON DELETE CASCADE,
    field TEXT NOT NULL,
    value_json TEXT NOT NULL CHECK (json_valid(value_json)),
    created_at INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted')),
    UNIQUE (job_id, field)
);
