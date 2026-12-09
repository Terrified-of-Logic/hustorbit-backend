CREATE TABLE student_profiles (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    department TEXT NOT NULL,
    major TEXT NOT NULL,
    entry_year INTEGER NOT NULL CHECK (entry_year BETWEEN 1900 AND 9999),
    grade_override INTEGER CHECK (grade_override BETWEEN 1 AND 10),
    target_recommendation_year INTEGER CHECK (target_recommendation_year BETWEEN entry_year AND 9999),
    preferences_json TEXT NOT NULL CHECK (json_valid(preferences_json)),
    version INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL
);
