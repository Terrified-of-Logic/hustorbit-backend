CREATE TABLE academic_grades_new (
    id TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    course_id TEXT NOT NULL,
    name TEXT NOT NULL,
    term TEXT NOT NULL,
    score REAL NOT NULL CHECK (score BETWEEN 0 AND 100),
    credits REAL NOT NULL CHECK (credits > 0 AND credits <= 60),
    course_code TEXT NOT NULL,
    retake INTEGER NOT NULL CHECK (retake IN (0, 1)),
    source TEXT NOT NULL CHECK (source IN ('manual', 'import')),
    confirmed_at INTEGER NOT NULL,
    category TEXT NOT NULL DEFAULT '' CHECK (category IN ('', '必修', '限选', '任选', '实践')),
    instructor TEXT NOT NULL DEFAULT '',
    grade_label TEXT NOT NULL DEFAULT '',
    graded_on TEXT NOT NULL DEFAULT ''
);
INSERT INTO academic_grades_new
    SELECT id, user_id, course_id, name, term, score, credits, course_code, retake,
           source, confirmed_at, category, instructor, grade_label, graded_on
    FROM academic_grades;
DROP TABLE academic_grades;
ALTER TABLE academic_grades_new RENAME TO academic_grades;
CREATE INDEX academic_grades_user ON academic_grades(user_id, term, id);

CREATE TABLE manual_courses_new (
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    name TEXT NOT NULL,
    term TEXT NOT NULL,
    credits REAL NOT NULL CHECK (credits > 0 AND credits <= 60),
    category TEXT NOT NULL,
    course_code TEXT NOT NULL,
    PRIMARY KEY (user_id, id)
);
INSERT INTO manual_courses_new
    SELECT user_id, id, name, term, credits, category, course_code FROM manual_courses;
DROP TABLE manual_courses;
ALTER TABLE manual_courses_new RENAME TO manual_courses;
