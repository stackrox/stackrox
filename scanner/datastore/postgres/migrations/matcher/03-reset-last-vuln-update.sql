-- Timestamps written before per-bundle ZIP entry times were recorded (ROX-36137)
-- hold the whole-bundle time, which overstates the freshness of stale bundles.
-- Mark all of them as unknown so each bundle is re-imported once and records its
-- own time. The epoch (not the zero time) keeps the matcher initialized, so
-- scanning continues with the existing data in the meantime.
--
-- Rows still holding the zero time are left alone: they belong to bundles whose
-- initial import never completed, and the zero time keeps the matcher
-- uninitialized until that import succeeds.
UPDATE last_vuln_update
SET update_timestamp = TIMESTAMP 'epoch'
WHERE update_timestamp <> TIMESTAMP '0001-01-01 00:00:00';
