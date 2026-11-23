ALTER TABLE mq_dead_letter DROP KEY idx_group_status, DROP COLUMN handle_request,
  DROP COLUMN handle_reason, DROP COLUMN handled_at, DROP COLUMN handled_by,
  DROP COLUMN attempts, DROP COLUMN status, DROP COLUMN record_id;
