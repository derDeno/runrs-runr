CREATE TABLE tasks (
    id TEXT PRIMARY KEY,
    profile TEXT NOT NULL,
    phase TEXT NOT NULL,
    reason TEXT NOT NULL,
    exit_code INTEGER,
    updated REAL NOT NULL DEFAULT (unixepoch('subsec'))
);
