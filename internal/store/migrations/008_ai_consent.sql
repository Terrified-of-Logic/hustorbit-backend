CREATE TABLE ai_consent (
    user_id INTEGER PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    share_profile INTEGER NOT NULL CHECK (share_profile IN (0, 1)),
    share_courses INTEGER NOT NULL CHECK (share_courses IN (0, 1)),
    share_grades INTEGER NOT NULL CHECK (share_grades IN (0, 1)),
    share_schedule INTEGER NOT NULL CHECK (share_schedule IN (0, 1)),
    personalization INTEGER NOT NULL CHECK (personalization IN (0, 1)),
    version INTEGER NOT NULL CHECK (version >= 1)
);
