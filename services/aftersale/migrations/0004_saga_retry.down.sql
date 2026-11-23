ALTER TABLE refund_saga DROP KEY idx_status_retry, DROP COLUMN last_error, DROP COLUMN next_retry_at, DROP COLUMN attempts,
  MODIFY status VARCHAR(16) NOT NULL;
