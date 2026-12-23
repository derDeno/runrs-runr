CREATE TABLE assignment_history (
    event_id INTEGER PRIMARY KEY,
    assignment_id TEXT NOT NULL REFERENCES reservations(id),
    at INTEGER NOT NULL,
    phase TEXT NOT NULL,
    reason TEXT NOT NULL,
    runner_id INTEGER NOT NULL,
    job_id INTEGER NOT NULL
);
CREATE INDEX assignment_history_lookup ON assignment_history (assignment_id, event_id);
INSERT INTO assignment_history (assignment_id, at, phase, reason, runner_id, job_id)
    SELECT id, changed_at, phase, reason, runner_id, actual_job FROM reservations;
