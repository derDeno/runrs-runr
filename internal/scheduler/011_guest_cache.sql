ALTER TABLE vm_instances ADD COLUMN cache_result TEXT NOT NULL DEFAULT '';
ALTER TABLE vm_instances ADD COLUMN cache_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE vm_instances ADD COLUMN cache_checked_at INTEGER;
ALTER TABLE vm_instances ADD COLUMN cache_decision TEXT NOT NULL DEFAULT '';
CREATE INDEX vm_cache_failures ON vm_instances(pool_id,cache_checked_at) WHERE cache_decision='blocked';
