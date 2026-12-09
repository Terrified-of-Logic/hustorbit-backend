ALTER TABLE academic_grades ADD COLUMN category TEXT NOT NULL DEFAULT '' CHECK (category IN ('', '必修', '限选', '任选', '实践'));
