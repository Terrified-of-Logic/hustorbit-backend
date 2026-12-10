ALTER TABLE academic_grades ADD COLUMN instructor TEXT NOT NULL DEFAULT '';
ALTER TABLE academic_grades ADD COLUMN grade_label TEXT NOT NULL DEFAULT '';
ALTER TABLE academic_grades ADD COLUMN graded_on TEXT NOT NULL DEFAULT '';
