-- Candidates can now correct the profile: add and remove on lists, set on
-- scalars, and a week scope that never touches the long-term profile.
CREATE TABLE profile_candidates_next (
    id TEXT PRIMARY KEY NOT NULL,
    job_id TEXT NOT NULL REFERENCES profile_extraction_jobs(id) ON DELETE CASCADE,
    field TEXT NOT NULL,
    op TEXT NOT NULL DEFAULT 'set' CHECK (op IN ('add', 'remove', 'set')),
    scope TEXT NOT NULL DEFAULT 'profile' CHECK (scope IN ('profile', 'week')),
    value_json TEXT NOT NULL CHECK (json_valid(value_json)),
    delta_json TEXT NOT NULL CHECK (json_valid(delta_json)),
    previous_json TEXT NOT NULL CHECK (json_valid(previous_json)),
    week_start TEXT,
    created_at INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted')),
    CHECK ((scope = 'week') = (week_start IS NOT NULL)),
    UNIQUE (job_id, field, scope)
);
INSERT INTO profile_candidates_next (id, job_id, field, op, scope, value_json, delta_json, previous_json, created_at, status)
SELECT id, job_id, field, 'set', 'profile', value_json, value_json, 'null', created_at, status FROM profile_candidates;
DROP TABLE profile_candidates;
ALTER TABLE profile_candidates_next RENAME TO profile_candidates;

-- Hours the student can spare in one calendar week. Overrides the long-term
-- weekly_hours preference for that week only.
CREATE TABLE profile_week_hours (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    week_start TEXT NOT NULL,
    hours REAL NOT NULL CHECK (hours >= 0 AND hours <= 60),
    source TEXT NOT NULL CHECK (source IN ('ai', 'user')),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (user_id, week_start)
);

-- Statements the extractor could not attribute to one field. They are shown
-- as a question instead of a guess.
CREATE TABLE profile_clarifications (
    id TEXT PRIMARY KEY NOT NULL,
    job_id TEXT NOT NULL REFERENCES profile_extraction_jobs(id) ON DELETE CASCADE,
    question TEXT NOT NULL,
    fields TEXT NOT NULL CHECK (json_valid(fields)),
    created_at INTEGER NOT NULL,
    UNIQUE (job_id, question)
);
