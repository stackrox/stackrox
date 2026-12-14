-- Timestamps written before per-bundle ZIP entry times were recorded (ROX-36137)
-- hold the whole-bundle time, which overstates the freshness of stale bundles.
-- Mark all of them as unknown so each bundle is re-imported once and records its
-- own time. The epoch (not the zero time) keeps the matcher initialized, so
-- scanning continues with the existing data in the meantime.
UPDATE last_vuln_update SET update_timestamp = TIMESTAMP 'epoch';
