-- 秒杀库存池（docs/platform/08 §4.5）：秒杀单只从活动池预占，reserved + sold <= total 是数据库层防超卖闸门。
CREATE TABLE flash_stock (
  act_sku_id BIGINT PRIMARY KEY,
  sku_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  total INT NOT NULL,
  reserved INT NOT NULL DEFAULT 0,
  sold INT NOT NULL DEFAULT 0,
  returned INT NOT NULL DEFAULT 0,
  closed BOOLEAN NOT NULL DEFAULT FALSE,
  created_at DATETIME(3) NOT NULL,
  KEY idx_sku (sku_id),
  CHECK (reserved >= 0 AND sold >= 0 AND reserved + sold <= total)
);

ALTER TABLE stock_reservation ADD COLUMN act_sku_id BIGINT NOT NULL DEFAULT 0;
