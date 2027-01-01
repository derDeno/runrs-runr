ALTER TABLE vm_instances ADD COLUMN idle_since INTEGER;
CREATE INDEX active_vm_pool ON vm_instances(pool_id) WHERE state != 'deleted';

ALTER TABLE vm_operations ADD COLUMN finished_at INTEGER;
CREATE INDEX vm_operation_history ON vm_operations(instance_id,action,started_at);
