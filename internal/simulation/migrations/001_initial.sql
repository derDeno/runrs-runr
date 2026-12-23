CREATE TABLE jobs (
    id INTEGER PRIMARY KEY,
    installation_id INTEGER NOT NULL,
    repository_id INTEGER NOT NULL,
    job_id INTEGER NOT NULL,
    organization TEXT NOT NULL,
    profile TEXT NOT NULL,
    queued_at INTEGER NOT NULL,
    UNIQUE (installation_id, repository_id, job_id)
);

CREATE TABLE assignments (
    id INTEGER PRIMARY KEY,
    job_id INTEGER NOT NULL UNIQUE REFERENCES jobs (id),
    slot INTEGER NOT NULL DEFAULT 1 CHECK (slot = 1),
    phase TEXT NOT NULL CHECK (phase IN ('reserved', 'running', 'completed', 'cleaned'))
);

CREATE UNIQUE INDEX one_occupied_slot ON assignments (slot) WHERE phase != 'cleaned';
CREATE INDEX job_queue ON jobs (profile, queued_at, id);
