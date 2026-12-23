ALTER TABLE tasks ADD COLUMN cache_key TEXT NOT NULL DEFAULT '';
CREATE TABLE cache_usage (
    key TEXT PRIMARY KEY,
    profile TEXT NOT NULL,
    last_used INTEGER NOT NULL,
    max_bytes INTEGER NOT NULL,
    max_hours INTEGER NOT NULL
);
