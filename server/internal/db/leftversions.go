package db

// LeftVersions is an SQL expression for sync_outbox.purge_left: the versions of
// the access list this device has accepted and left so far, as a JSON object of
// hash to left_at ("" if not known). A version left again later gets a new left_at.
const LeftVersions = `(SELECT json_group_object(hash, COALESCE(left_at, '')) FROM sync_acl_branches
	WHERE left_at IS NOT NULL OR recheck IS NOT NULL)`
