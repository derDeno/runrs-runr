ALTER TABLE vm_instances ADD COLUMN pilot_volume TEXT NOT NULL DEFAULT '';
ALTER TABLE vm_instances ADD COLUMN pilot_digest TEXT NOT NULL DEFAULT '';
