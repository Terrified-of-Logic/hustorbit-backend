CREATE TABLE catalog_reviews (
    kind TEXT NOT NULL CHECK (kind IN ('competitions','curricula','policies')),
    entity_id TEXT NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('draft','pending_review','approved')),
    payload TEXT NOT NULL CHECK (json_valid(payload)),
    base_hash TEXT NOT NULL,
    version INTEGER NOT NULL CHECK (version > 0),
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (kind,entity_id)
);

CREATE TABLE catalog_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor TEXT NOT NULL,
    kind TEXT NOT NULL,
    entity_id TEXT NOT NULL,
    action TEXT NOT NULL,
    previous_payload TEXT CHECK (previous_payload IS NULL OR json_valid(previous_payload)),
    next_payload TEXT CHECK (next_payload IS NULL OR json_valid(next_payload)),
    created_at INTEGER NOT NULL
);
CREATE INDEX catalog_audit_entity ON catalog_audit (kind,entity_id,id DESC);
