-- 消费 product.skus_changed（docs/platform/10 §1 vc_product）：consumed_message 按事件 ID 去重；
-- spu_sku_sync 记录每个商品已应用的规格快照最大版本，乱序到达的旧快照不再应用。
CREATE TABLE consumed_message (
  consumer_group VARCHAR(64) NOT NULL,
  message_key VARCHAR(64) NOT NULL,
  consumed_at DATETIME(3) NOT NULL,
  PRIMARY KEY (consumer_group, message_key),
  KEY idx_time (consumed_at)
);

CREATE TABLE spu_sku_sync (
  spu_id BIGINT PRIMARY KEY,
  version BIGINT NOT NULL
);
