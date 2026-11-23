-- merchant_db：入驻申请、店铺、商家员工、类目与运费模板（docs/platform/09 §2）。
CREATE TABLE merchant_application (
  id BIGINT PRIMARY KEY,
  applicant_staff_id BIGINT NOT NULL,
  entity_type VARCHAR(16) NOT NULL,      -- individual / enterprise
  entity_name VARCHAR(128) NOT NULL,
  credit_code VARCHAR(32) NOT NULL,       -- 统一社会信用代码
  legal_person VARCHAR(64) NOT NULL,
  contact VARCHAR(128) NOT NULL,
  status VARCHAR(16) NOT NULL DEFAULT 'draft', -- draft / pending_review / approved / rejected
  reject_reason VARCHAR(256) NOT NULL DEFAULT '',
  version INT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  credit_active_key VARCHAR(32) GENERATED ALWAYS AS (
    CASE WHEN status IN ('pending_review', 'approved') THEN credit_code ELSE NULL END
  ) STORED,
  KEY idx_staff (applicant_staff_id, id),
  KEY idx_status (status),
  UNIQUE KEY uk_credit_code_active (credit_active_key)
);

CREATE TABLE shop (
  id BIGINT PRIMARY KEY,
  application_id BIGINT NOT NULL,
  name VARCHAR(128) NOT NULL,
  logo_key VARCHAR(256) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'active', -- active / frozen / terminated
  commission_plan_id BIGINT NOT NULL DEFAULT 0,
  rating INT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_name (name),
  UNIQUE KEY uk_application (application_id)
);

CREATE TABLE merchant_account (
  id BIGINT PRIMARY KEY,
  phone_digest VARCHAR(64) NOT NULL,
  password_hash VARCHAR(256) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_phone_digest (phone_digest)
);

CREATE TABLE shop_staff (
  shop_id BIGINT NOT NULL,
  account_id BIGINT NOT NULL,
  role VARCHAR(16) NOT NULL,             -- owner / operator / service / finance
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (shop_id, account_id),
  UNIQUE KEY uk_shop_account (shop_id, account_id),
  KEY idx_account (account_id)
);

CREATE TABLE shop_category (
  shop_id BIGINT NOT NULL,
  category_id BIGINT NOT NULL,
  PRIMARY KEY (shop_id, category_id)
);

CREATE TABLE shipping_template (
  id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  charge_by VARCHAR(16) NOT NULL,         -- quantity / weight
  rules JSON NOT NULL,
  free_threshold_cents BIGINT NOT NULL DEFAULT 0,
  excluded_regions JSON NOT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  KEY idx_shop (shop_id)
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
