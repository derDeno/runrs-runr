CREATE TABLE deliveries (
    id INTEGER PRIMARY KEY,
    app TEXT NOT NULL,
    delivery TEXT NOT NULL,
    observation BLOB,
    UNIQUE (app, delivery)
);

CREATE INDEX pending_deliveries ON deliveries (id) WHERE observation IS NOT NULL;

CREATE TABLE github_jobs (
    installation_id INTEGER NOT NULL,
    repository_id INTEGER NOT NULL,
    job_id INTEGER NOT NULL,
    run_id INTEGER NOT NULL,
    attempt INTEGER NOT NULL,
    name TEXT NOT NULL,
    profile TEXT NOT NULL,
    state INTEGER NOT NULL CHECK (state BETWEEN 1 AND 3),
    conclusion TEXT NOT NULL,
    PRIMARY KEY (installation_id, repository_id, job_id)
);

CREATE TABLE sync_status (
    installation_id INTEGER PRIMARY KEY,
    last_success INTEGER NOT NULL
);
