CREATE TABLE vm_diagnostic_policy (
    id INTEGER PRIMARY KEY CHECK(id=1),
    days INTEGER NOT NULL CHECK(days BETWEEN 1 AND 90),
    revision INTEGER NOT NULL
);
INSERT INTO vm_diagnostic_policy VALUES(1,14,1);

CREATE TABLE vm_diagnostics (
    assignment_id TEXT PRIMARY KEY REFERENCES reservations(id),
    instance_id TEXT NOT NULL REFERENCES vm_instances(instance_id),
    generation INTEGER NOT NULL,
    started_at INTEGER NOT NULL,
    running_at INTEGER,
    stop_at INTEGER,
    ended_at INTEGER,
    changed_at INTEGER NOT NULL,
    flags INTEGER NOT NULL CHECK(flags BETWEEN 0 AND 4095),
    exit_code INTEGER CHECK(exit_code BETWEEN 0 AND 255),
    interrupted INTEGER NOT NULL CHECK(interrupted IN (0,1))
);
CREATE INDEX recent_vm_diagnostics ON vm_diagnostics(changed_at DESC,assignment_id);
CREATE INDEX instance_diagnostics ON vm_diagnostics(instance_id,generation);
CREATE TRIGGER bound_vm_diagnostics AFTER INSERT ON vm_diagnostics
WHEN (SELECT count(*) FROM vm_diagnostics)>10000
BEGIN
    DELETE FROM vm_diagnostics WHERE assignment_id=(
        SELECT assignment_id FROM vm_diagnostics ORDER BY changed_at,assignment_id DESC LIMIT 1
    );
END;
