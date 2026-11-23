-- 售后全链路（docs/platform/04 §10、05 §6、08 §5）：交易号用于原路退款，申请说明、退货地址快照与退货运单落库；
-- 订单行与店铺名快照供列表展示；协商记录增加动作名并放宽备注（原因 + 说明）；超时扫描按 (status, deadline_at) 全局查找到期单据；状态迁移同事务写本地消息表。
ALTER TABLE aftersale
  ADD COLUMN trade_no VARCHAR(32) NOT NULL DEFAULT '' AFTER order_no,
  ADD COLUMN description VARCHAR(500) NOT NULL DEFAULT '' AFTER reason,
  ADD COLUMN shop_name VARCHAR(100) NOT NULL DEFAULT '' AFTER shop_id,
  ADD COLUMN line_snapshot JSON NOT NULL DEFAULT (JSON_OBJECT()) AFTER shop_name,
  ADD COLUMN return_address VARCHAR(255) NULL,
  ADD COLUMN return_carrier VARCHAR(32) NULL,
  ADD COLUMN return_waybill_no VARCHAR(20) NULL,
  ADD KEY idx_status_deadline (status, deadline_at);
ALTER TABLE aftersale_log ADD COLUMN action VARCHAR(32) NOT NULL DEFAULT '' AFTER actor,
  MODIFY reason VARCHAR(1024) NOT NULL DEFAULT '';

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
