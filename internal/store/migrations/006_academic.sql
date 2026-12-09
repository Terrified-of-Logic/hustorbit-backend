CREATE TABLE academic_curricula (
    id TEXT PRIMARY KEY NOT NULL,
    college TEXT NOT NULL,
    major TEXT NOT NULL,
    enrollment_year INTEGER NOT NULL,
    direction TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('draft', 'pending_review', 'published', 'expired')),
    payload TEXT NOT NULL CHECK (json_valid(payload))
);

CREATE INDEX academic_curricula_scope ON academic_curricula(college, major, enrollment_year, direction);

CREATE TABLE academic_policies (
    id TEXT PRIMARY KEY NOT NULL,
    college TEXT NOT NULL,
    cohort INTEGER NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('draft', 'pending_review', 'published', 'expired', 'unverified')),
    first_academic_years INTEGER NOT NULL DEFAULT 0,
    payload TEXT NOT NULL CHECK (json_valid(payload))
);

CREATE INDEX academic_policies_scope ON academic_policies(college, cohort);

INSERT INTO academic_policies (id, college, cohort, status, payload) VALUES
    ('general', '', 0, 'published', '{"id":"general","status":"published","includedCategories":["必修","限选","任选","实践"],"precision":2,"clauses":[],"notes":["Hustorbit 通用估算使用已确认的数值成绩和学分，以学分为权重。重修等多条历史记录由用户核对本次计入范围。"]}');

CREATE TABLE academic_curriculum_selections (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    curriculum_id TEXT NOT NULL REFERENCES academic_curricula(id)
);

CREATE TABLE academic_grades (
    id TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    name TEXT NOT NULL,
    term TEXT NOT NULL,
    score REAL NOT NULL CHECK (score BETWEEN 0 AND 100),
    credits REAL NOT NULL CHECK (credits BETWEEN 0.5 AND 10),
    course_code TEXT NOT NULL,
    retake INTEGER NOT NULL CHECK (retake IN (0, 1)),
    source TEXT NOT NULL CHECK (source IN ('manual', 'import')),
    confirmed_at INTEGER NOT NULL
);

CREATE INDEX academic_grades_user ON academic_grades(user_id, term, id);

CREATE TABLE academic_scenarios (
    id TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    policy_id TEXT REFERENCES academic_policies(id),
    name TEXT NOT NULL,
    course_ids TEXT NOT NULL CHECK (json_valid(course_ids) AND json_type(course_ids) = 'array'),
    expected TEXT NOT NULL CHECK (json_valid(expected) AND json_type(expected) = 'object'),
    stale INTEGER NOT NULL DEFAULT 0 CHECK (stale IN (0, 1)),
    updated_at INTEGER NOT NULL
);

CREATE INDEX academic_scenarios_user ON academic_scenarios(user_id, updated_at, id);
