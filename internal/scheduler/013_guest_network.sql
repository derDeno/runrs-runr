ALTER TABLE vm_instances ADD COLUMN guest_mac_hash TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX live_guest_mac ON vm_instances(guest_mac_hash)
 WHERE state!='deleted' AND guest_mac_hash!='';
