-- marketing_db：优惠券模板与用户券（docs/platform/09 §5）。
CREATE TABLE coupon_template (
  id BIGINT PRIMARY KEY,
  issuer VARCHAR(16) NOT NULL,           -- platform / shop
  shop_id BIGINT NOT NULL DEFAULT 0,
  type VARCHAR(16) NOT NULL,             -- full_reduction / discount
  threshold_cents BIGINT NOT NULL,
  value BIGINT NOT NULL,
  max_discount_cents BIGINT NOT NULL DEFAULT 0,
  total BIGINT NOT NULL,
  claimed BIGINT NOT NULL DEFAULT 0,
  per_user_limit INT NOT NULL,
  scope JSON NULL,
  valid_from DATETIME(3) NOT NULL,
  valid_to DATETIME(3) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'draft', -- draft / active / ended
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  KEY idx_issuer_status (issuer, status)
);

CREATE TABLE user_coupon (
  id BIGINT PRIMARY KEY,
  template_id BIGINT NOT NULL,
  user_id BIGINT NOT NULL,
  claim_seq INT NOT NULL,               -- 该用户在该模板下的第几张
  status VARCHAR(16) NOT NULL DEFAULT 'unused', -- unused / locked / used / expired
  lock_trade_no VARCHAR(32) NOT NULL DEFAULT '',
  lock_expires_at DATETIME(3) NULL,     -- 锁的过期回收时间
  used_order_no VARCHAR(32) NOT NULL DEFAULT '',
  idempotency_key VARCHAR(64) NOT NULL DEFAULT '',
  claim_idem_key VARCHAR(64) GENERATED ALWAYS AS (NULLIF(idempotency_key, '')) STORED,
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_tpl_user_seq (template_id, user_id, claim_seq),
  UNIQUE KEY uk_claim_idem (user_id, template_id, claim_idem_key),
  KEY idx_user_status_expire (user_id, status, expires_at),
  KEY idx_lock_expire (status, lock_expires_at)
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
