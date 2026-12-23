DROP INDEX one_slot_per_host;
CREATE UNIQUE INDEX one_slot_per_profile_on_host ON reservations(host, profile) WHERE phase != 'closed';
