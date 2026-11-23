CREATE TABLE shop_product_visit (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  visit_day DATE NOT NULL,
  visitor_hash BINARY(32) NOT NULL,
  spu_id BIGINT NOT NULL,
  first_seen_at DATETIME(6) NOT NULL,
  source VARCHAR(16) NOT NULL,
  UNIQUE KEY uk_shop_day_visitor_spu(shop_id,visit_day,visitor_hash,spu_id)
);
