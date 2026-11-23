CREATE TABLE mock_reversal (
  payment_no VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  amount_cents BIGINT NOT NULL,
  paid_at_ms BIGINT NOT NULL,
  next_attempt_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  reversed_at DATETIME(3) NULL,
  KEY idx_due (reversed_at, next_attempt_at, payment_no)
);

CREATE TABLE mock_reconcile_cursor (
  id TINYINT PRIMARY KEY,
  next_day DATE NOT NULL
);
-- 从启用前一个北京时间交易日起补跑，早于启用日的账单仍可手工补跑。
INSERT INTO mock_reconcile_cursor (id, next_day) VALUES (1, DATE(UTC_TIMESTAMP(3) + INTERVAL 8 HOUR) - INTERVAL 1 DAY);
