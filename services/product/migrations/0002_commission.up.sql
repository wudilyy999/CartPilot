-- 类目佣金费率（基点，500 = 5%），下单时写入订单行快照（docs/platform/08 §6.1、09 §3）。
ALTER TABLE category ADD COLUMN commission_rate_bp INT NOT NULL DEFAULT 500 AFTER sort;
