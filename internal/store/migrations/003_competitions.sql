CREATE TABLE competition_editions (
    edition_id TEXT PRIMARY KEY NOT NULL,
    competition_id TEXT NOT NULL
);

CREATE INDEX competition_editions_competition_id ON competition_editions(competition_id);

CREATE TABLE competition_edition_versions (
    edition_id TEXT NOT NULL REFERENCES competition_editions(edition_id),
    version INTEGER NOT NULL CHECK (version > 0),
    publication_status TEXT NOT NULL CHECK (publication_status IN ('published', 'cancelled', 'withdrawn')),
    content_sha TEXT NOT NULL,
    source_commit TEXT,
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    imported_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (edition_id, version)
);

CREATE TABLE competition_imports (
    source_commit TEXT PRIMARY KEY NOT NULL,
    content_sha TEXT NOT NULL,
    imported_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE VIEW current_competition_editions AS
SELECT e.competition_id, e.edition_id, v.version, v.publication_status,
       v.content_sha, v.source_commit, v.payload
FROM competition_editions e JOIN competition_edition_versions v USING (edition_id)
WHERE v.version = (
    SELECT MAX(history.version)
    FROM competition_edition_versions history
    WHERE history.edition_id = e.edition_id
);
