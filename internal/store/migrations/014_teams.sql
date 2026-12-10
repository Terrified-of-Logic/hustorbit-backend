CREATE TABLE teams (
    id TEXT PRIMARY KEY,
    owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    competition_id TEXT NOT NULL REFERENCES competition_editions(edition_id),
    name TEXT NOT NULL,
    intro TEXT NOT NULL,
    max_size INTEGER NOT NULL CHECK (max_size BETWEEN 2 AND 12),
    needed_roles TEXT NOT NULL CHECK (json_valid(needed_roles)),
    checked TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(checked)),
    created_at INTEGER NOT NULL
);

CREATE TABLE team_members (
    team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    joined_at INTEGER NOT NULL,
    PRIMARY KEY(team_id,user_id)
);
CREATE INDEX team_members_user ON team_members(user_id,team_id);

CREATE TABLE team_applications (
    team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status TEXT NOT NULL CHECK (status IN ('pending','accepted','rejected')),
    created_at INTEGER NOT NULL,
    PRIMARY KEY(team_id,user_id)
);

CREATE TABLE team_tasks (
    id TEXT PRIMARY KEY,
    team_id TEXT NOT NULL REFERENCES teams(id) ON DELETE CASCADE,
    assignee_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
    title TEXT NOT NULL,
    done INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0,1)),
    created_at INTEGER NOT NULL
);
