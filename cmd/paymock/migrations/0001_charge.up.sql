-- paymock_db：通道流水独立于平台 payment_db。
CREATE TABLE charge (
  payment_no VARCHAR(32) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  amount_cents BIGINT NOT NULL,
  paid_at DATETIME(3) NOT NULL,
  reversed_at DATETIME(3) NULL,
  KEY idx_paid_at (paid_at, payment_no)
);
