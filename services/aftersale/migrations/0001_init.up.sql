-- aftersale_db：售后单、协商记录与退款 Saga（docs/platform/09 §10）。
CREATE TABLE aftersale (
  as_no VARCHAR(32) PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  order_item_id BIGINT NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  type VARCHAR(16) NOT NULL,          -- refund_only / return_refund
  status VARCHAR(16) NOT NULL,        -- requested/approved/returning/returned/refunding/refunded/rejected/escalated/ruled/closed/cancelled
  reason VARCHAR(500) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  amount_cents BIGINT NOT NULL,
  active_slot INT NOT NULL DEFAULT 0, -- 同一订单行的第几张售后单
  deadline_at DATETIME(3) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_item_active (order_item_id, active_slot),
  KEY idx_shop_status_deadline (shop_id, status, deadline_at),
  KEY idx_buyer (buyer_id, status, created_at)
);

CREATE TABLE aftersale_log (
  id BIGINT PRIMARY KEY,
  as_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(16) NOT NULL DEFAULT '',
  to_status VARCHAR(16) NOT NULL,
  actor VARCHAR(16) NOT NULL,         -- buyer / merchant / platform / system
  reason VARCHAR(500) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_as (as_no, id)
);

-- Saga：每笔售后单最多一条，步骤按 step_no 有序，唯一键保证幂等。
CREATE TABLE refund_saga (
  id BIGINT PRIMARY KEY,
  as_no VARCHAR(32) NOT NULL UNIQUE,
  status VARCHAR(16) NOT NULL,        -- running / done / failed
  current_step INT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL
);
CREATE TABLE refund_saga_step (
  id BIGINT PRIMARY KEY,
  saga_id BIGINT NOT NULL,
  step_no INT NOT NULL,
  name VARCHAR(32) NOT NULL,
  status VARCHAR(16) NOT NULL,        -- pending / done / failed
  attempts INT NOT NULL DEFAULT 0,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_saga_step (saga_id, step_no)
);
