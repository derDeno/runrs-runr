CREATE TABLE guest_identities (
    instance_id TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK (generation > 0),
    plan_id TEXT NOT NULL,
    uuid TEXT NOT NULL UNIQUE,
    fingerprint TEXT NOT NULL UNIQUE,
    verified_at INTEGER NOT NULL,
    expires_at INTEGER NOT NULL CHECK (expires_at > verified_at),
    revoked INTEGER NOT NULL DEFAULT 0 CHECK (revoked IN (0,1)),
    PRIMARY KEY (instance_id, generation)
);
