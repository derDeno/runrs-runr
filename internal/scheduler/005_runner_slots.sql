DROP INDEX one_slot_per_profile_on_host;
CREATE INDEX active_host_profiles ON reservations(host, profile) WHERE phase != 'closed';
