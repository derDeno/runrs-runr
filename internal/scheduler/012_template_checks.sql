ALTER TABLE vm_instances ADD COLUMN manifest_key TEXT NOT NULL DEFAULT '';
ALTER TABLE vm_instances ADD COLUMN template_test INTEGER NOT NULL DEFAULT 0;
ALTER TABLE vm_instances ADD COLUMN template_result TEXT NOT NULL DEFAULT '';
ALTER TABLE vm_instances ADD COLUMN template_checked_at INTEGER;
ALTER TABLE vm_instances ADD COLUMN template_metrics TEXT NOT NULL DEFAULT '{}';
CREATE UNIQUE INDEX one_template_trial ON vm_instances(pool_id,pool_revision) WHERE template_test=1;
CREATE INDEX template_trials ON vm_instances(manifest_key) WHERE template_test=1;
