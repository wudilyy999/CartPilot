CREATE TABLE aftersale_ruling (
  as_no VARCHAR(32) PRIMARY KEY,
  operation_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL UNIQUE,
  decision VARCHAR(16) NOT NULL,
  requested_cents BIGINT NOT NULL,
  ruled_cents BIGINT NOT NULL,
  reason VARCHAR(500) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
);

ALTER TABLE aftersale ADD KEY idx_arbitration_queue (status, updated_at, as_no);
