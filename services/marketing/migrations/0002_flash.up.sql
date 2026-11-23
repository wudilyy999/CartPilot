CREATE TABLE flash_session (
  id BIGINT PRIMARY KEY,
  start_at DATETIME(3) NOT NULL,
  end_at DATETIME(3) NOT NULL,
  register_deadline DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
);

CREATE TABLE flash_activity_sku (
  id BIGINT PRIMARY KEY,
  session_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  flash_price_cents BIGINT NOT NULL,
  total INT NOT NULL,
  per_user_limit INT NOT NULL,
  status VARCHAR(24) NOT NULL,
  reserved INT NOT NULL DEFAULT 0,
  warm_started BOOLEAN NOT NULL DEFAULT FALSE,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_session_sku (session_id, sku_id),
  KEY idx_status (status)
);

CREATE TABLE flash_buyer (
  act_sku_id BIGINT NOT NULL,
  user_id BIGINT NOT NULL,
  qty INT NOT NULL DEFAULT 0,
  PRIMARY KEY (act_sku_id, user_id)
);

CREATE TABLE flash_reservation (
  reservation_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  act_sku_id BIGINT NOT NULL,
  user_id BIGINT NOT NULL,
  address_id BIGINT NOT NULL,
  qty INT NOT NULL,
  status VARCHAR(24) NOT NULL,
  trade_no VARCHAR(64) NOT NULL DEFAULT '',
  trade_key VARCHAR(64) GENERATED ALWAYS AS (NULLIF(trade_no, '')) STORED,
  reason VARCHAR(256) NOT NULL DEFAULT '',
  release_pending BOOLEAN NOT NULL DEFAULT FALSE,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  UNIQUE KEY uk_trade (trade_key),
  KEY idx_act_status (act_sku_id, status),
  KEY idx_release (release_pending)
);

CREATE TABLE marketing_order_result (
  trade_no VARCHAR(32) PRIMARY KEY,
  status VARCHAR(16) NOT NULL
);
