-- inventory_db（docs/platform/08 §2.3 / 09 §4）。
CREATE TABLE sku_stock (
  sku_id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  available INT NOT NULL,
  reserved INT NOT NULL DEFAULT 0,
  sold INT NOT NULL DEFAULT 0,
  version BIGINT NOT NULL DEFAULT 1,
  CHECK (available >= 0 AND reserved >= 0)
);

CREATE TABLE stock_reservation (
  trade_no VARCHAR(32) NOT NULL,
  sku_id BIGINT NOT NULL,
  quantity INT NOT NULL,
  status TINYINT NOT NULL DEFAULT 1,  -- 1 预占 2 已确认 3 已释放
  expires_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (trade_no, sku_id),
  KEY idx_status_expires (status, expires_at)
);

CREATE TABLE stock_ledger (
  id BIGINT PRIMARY KEY,
  sku_id BIGINT NOT NULL,
  biz_type VARCHAR(24) NOT NULL,     -- reserve / confirm / release
  biz_no VARCHAR(32) NOT NULL,
  delta_available INT NOT NULL,
  delta_reserved INT NOT NULL,
  delta_sold INT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_biz (biz_type, biz_no, sku_id)
);

CREATE TABLE restock_subscription (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (sku_id, user_id)
);
