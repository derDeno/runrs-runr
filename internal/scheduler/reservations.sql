CREATE TABLE reservations (
    id TEXT PRIMARY KEY,
    host TEXT NOT NULL,
    generation INTEGER NOT NULL,
    installation INTEGER NOT NULL,
    organization TEXT NOT NULL,
    profile TEXT NOT NULL,
    phase TEXT NOT NULL,
    changed_at INTEGER NOT NULL,
    runner_id INTEGER NOT NULL DEFAULT 0,
    actual_job INTEGER NOT NULL DEFAULT 0,
    actual_repository INTEGER NOT NULL DEFAULT 0,
    reason TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX one_slot_per_host ON reservations(host) WHERE phase != 'closed';
CREATE INDEX active_profiles ON reservations(profile) WHERE phase != 'closed';
CREATE TABLE turns (
    profile TEXT PRIMARY KEY,
    installation INTEGER NOT NULL
);
