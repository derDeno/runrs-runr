CREATE TABLE vm_guest_access (
    instance_id TEXT PRIMARY KEY REFERENCES vm_instances(instance_id),
    request_id TEXT NOT NULL REFERENCES vm_operations(request_id),
    provider_id TEXT NOT NULL,
    provider_revision INTEGER NOT NULL,
    manager_id TEXT NOT NULL,
    role_id TEXT NOT NULL,
    vmid INTEGER NOT NULL,
    started_at INTEGER NOT NULL
);
