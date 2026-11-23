ALTER TABLE refund_saga_step DROP COLUMN lease_until,
  MODIFY status VARCHAR(16) NOT NULL;
