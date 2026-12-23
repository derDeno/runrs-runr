ALTER TABLE github_jobs ADD COLUMN queued_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE github_jobs ADD COLUMN runner_id INTEGER NOT NULL DEFAULT 0;
ALTER TABLE github_jobs ADD COLUMN pilot_target INTEGER NOT NULL DEFAULT 0;
CREATE INDEX github_pilot_queue ON github_jobs (state, pilot_target, installation_id, profile, queued_at);
CREATE INDEX github_runner_job ON github_jobs (installation_id, runner_id);
