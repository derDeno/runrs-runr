ALTER TABLE vm_instances ADD COLUMN guest_bound_at INTEGER;
CREATE INDEX vm_activity ON vm_operations(finished_at,instance_id);
CREATE INDEX vm_reservation ON reservations(host,generation);
