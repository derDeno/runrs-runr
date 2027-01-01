CREATE TABLE vm_instances (
    instance_id TEXT PRIMARY KEY NOT NULL,
    provider_id TEXT NOT NULL,
    cluster_scope TEXT NOT NULL,
    external_id TEXT NOT NULL,
    node TEXT NOT NULL,
    resource_pool TEXT NOT NULL,
    pool_id TEXT NOT NULL,
    pool_revision INTEGER NOT NULL CHECK (pool_revision > 0),
    template_revision TEXT NOT NULL,
    generation INTEGER NOT NULL CHECK (generation > 0),
    owner_id TEXT NOT NULL,
    state TEXT NOT NULL,
    desired_state TEXT NOT NULL,
    deadline INTEGER NOT NULL,
    last_seen INTEGER,
    guest_uuid TEXT,
    consumed_at INTEGER
);
CREATE UNIQUE INDEX active_vm_target ON vm_instances(cluster_scope, external_id)
    WHERE state != 'deleted';

CREATE TABLE vm_operations (
    request_id TEXT PRIMARY KEY NOT NULL,
    instance_id TEXT NOT NULL REFERENCES vm_instances(instance_id),
    generation INTEGER NOT NULL,
    action TEXT NOT NULL,
    parameter_hash BLOB NOT NULL,
    task_node TEXT,
    task_id TEXT,
    started_at INTEGER NOT NULL,
    next_check INTEGER,
    attempts INTEGER NOT NULL,
    result TEXT
);
CREATE UNIQUE INDEX active_vm_operation ON vm_operations(instance_id)
    WHERE result IS NULL;
