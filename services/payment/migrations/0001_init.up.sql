-- payment_db（docs/platform/09 §8）。
CREATE TABLE payment (
  payment_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  channel VARCHAR(24) NOT NULL,
  amount_cents BIGINT NOT NULL,
  status VARCHAR(16) NOT NULL,
  -- 同一交易只能有一个 paying 单：生成列在 paying 时为 1，否则 NULL（NULL 不参与唯一约束）。
  active_flag TINYINT GENERATED ALWAYS AS (CASE WHEN status='paying' THEN 1 ELSE NULL END) STORED,
  channel_txn_no VARCHAR(64) NOT NULL DEFAULT '',
  -- 归一化空串为 NULL，使多个未回调支付单的 channel_txn_no 不互相冲突。
  channel_txn_key VARCHAR(64) GENERATED ALWAYS AS (NULLIF(channel_txn_no, '')) STORED,
  paid_at DATETIME(3) NULL,
  late_credit TINYINT NOT NULL DEFAULT 0,  -- 关单后到账
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_trade_active (trade_no, active_flag),
  UNIQUE KEY uk_channel_txn (channel_txn_key),
  KEY idx_trade (trade_no)
);

CREATE TABLE payment_notify_log (
  id BIGINT PRIMARY KEY,
  payment_no VARCHAR(32) NOT NULL,
  raw TEXT NOT NULL,
  verified TINYINT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_payment (payment_no)
);

CREATE TABLE payment_anomaly (
  id BIGINT PRIMARY KEY,
  payment_no VARCHAR(32) NOT NULL,
  kind VARCHAR(32) NOT NULL,     -- amount_mismatch / late_credit
  detail VARCHAR(512) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_payment (payment_no)
);

CREATE TABLE outbox (
  id BIGINT PRIMARY KEY,
  seq BIGINT NOT NULL AUTO_INCREMENT,
  topic VARCHAR(64) NOT NULL,
  tag VARCHAR(64) NOT NULL,
  sharding_key VARCHAR(64) NOT NULL DEFAULT '',
  payload JSON NOT NULL,
  deliver_at DATETIME(3) NULL,
  status TINYINT NOT NULL DEFAULT 0,
  attempts INT NOT NULL DEFAULT 0,
  next_retry_at DATETIME(3) NOT NULL,
  last_error VARCHAR(512) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  delivered_at DATETIME(3) NULL,
  UNIQUE KEY uk_seq (seq),
  KEY idx_pending (status, seq),
  KEY idx_key_pending (sharding_key, status, seq),
  KEY idx_delivered (status, delivered_at)
);
CREATE TABLE consumed_message (
  consumer_group VARCHAR(64) NOT NULL,
  message_key VARCHAR(64) NOT NULL,
  consumed_at DATETIME(3) NOT NULL,
  PRIMARY KEY (consumer_group, message_key),
  KEY idx_time (consumed_at)
);
