ALTER TABLE vm_instances ADD COLUMN placement_id TEXT NOT NULL DEFAULT '';
CREATE INDEX vm_live_placement ON vm_instances(cluster_scope,node,placement_id) WHERE state!='deleted';
