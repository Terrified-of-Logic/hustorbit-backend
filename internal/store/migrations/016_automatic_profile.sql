-- Existing saved settings and in-flight suggestions keep their original behavior.
ALTER TABLE ai_consent ADD COLUMN auto_apply_profile INTEGER NOT NULL DEFAULT 0 CHECK (auto_apply_profile IN (0, 1));
ALTER TABLE profile_extraction_jobs ADD COLUMN auto_apply_profile INTEGER NOT NULL DEFAULT 0 CHECK (auto_apply_profile IN (0, 1));

INSERT INTO ai_consent
    (user_id, share_profile, share_courses, share_grades, share_schedule, personalization, version, extract_profile, auto_apply_profile)
SELECT id, 1, 0, 0, 0, 1, 1, 1, 1
FROM users
WHERE NOT EXISTS (SELECT 1 FROM ai_consent WHERE user_id = users.id);

CREATE TRIGGER user_default_profile_settings AFTER INSERT ON users
BEGIN
    INSERT INTO ai_consent
        (user_id, share_profile, share_courses, share_grades, share_schedule, personalization, version, extract_profile, auto_apply_profile)
    VALUES (NEW.id, 1, 0, 0, 0, 1, 1, 1, 1);
END;
