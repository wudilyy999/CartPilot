-- 按店铺和营业日 03:00 窗口固定审阅快照，空批次也保留，重跑不会改变已呈报的金额。
CREATE TABLE settlement_cycle (
  id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  cutoff_at DATETIME(3) NOT NULL,
  status VARCHAR(16) NOT NULL, -- pending_review / empty / approved / rejected
  amount_cents BIGINT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  review_request_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  reviewer_id BIGINT NULL,
  reviewed_at DATETIME(3) NULL,
  UNIQUE KEY uk_shop_cutoff (shop_id, cutoff_at),
  UNIQUE KEY uk_review_request (review_request_id),
  KEY idx_shop_status (shop_id, status)
);

-- 有进行中售后或缺少完成凭据的订单只记待核原因；成功审核仅转出无待核原因的订单净额。
CREATE TABLE settlement_cycle_item (
  cycle_id BIGINT NOT NULL,
  order_no VARCHAR(64) NOT NULL,
  amount_cents BIGINT NOT NULL,
  hold_reason VARCHAR(32) NOT NULL DEFAULT '',
  PRIMARY KEY (cycle_id, order_no)
);
