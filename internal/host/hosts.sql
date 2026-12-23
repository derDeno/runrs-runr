CREATE TABLE hosts (
    name TEXT PRIMARY KEY,
    generation INTEGER NOT NULL DEFAULT 1,
    code_hash BLOB UNIQUE,
    deadline INTEGER NOT NULL,
    csr BLOB,
    approved INTEGER NOT NULL DEFAULT 0,
    revoked INTEGER NOT NULL DEFAULT 0,
    serial TEXT NOT NULL DEFAULT '',
    previous_serial TEXT NOT NULL DEFAULT '',
    certificate TEXT NOT NULL DEFAULT '',
    report BLOB,
    last_seen INTEGER
);
