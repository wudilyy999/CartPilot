-- 改价、调整规格与详情正文在同一事务发布新缓存版本。
CREATE TABLE product_detail_revision (spu_id BIGINT PRIMARY KEY, stamp BINARY(16) NOT NULL);
INSERT INTO product_detail_revision SELECT id,UUID_TO_BIN(UUID()) FROM spu;
CREATE TRIGGER product_cache_spu_detail_insert AFTER INSERT ON spu_detail FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (NEW.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
END;
CREATE TRIGGER product_cache_spu_detail_update AFTER UPDATE ON spu_detail FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (NEW.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
  IF OLD.spu_id<>NEW.spu_id THEN
    INSERT INTO product_detail_revision (spu_id, stamp) VALUES (OLD.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
  END IF;
END;
CREATE TRIGGER product_cache_spu_detail_delete AFTER DELETE ON spu_detail FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (OLD.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
END;
CREATE TRIGGER product_cache_sku_insert AFTER INSERT ON sku FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (NEW.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
END;
CREATE TRIGGER product_cache_sku_update AFTER UPDATE ON sku FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (NEW.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
  IF OLD.spu_id<>NEW.spu_id THEN
    INSERT INTO product_detail_revision (spu_id, stamp) VALUES (OLD.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
  END IF;
END;
CREATE TRIGGER product_cache_sku_delete AFTER DELETE ON sku FOR EACH ROW
BEGIN
  INSERT INTO product_detail_revision (spu_id, stamp) VALUES (OLD.spu_id, UUID_TO_BIN(UUID())) ON DUPLICATE KEY UPDATE stamp=UUID_TO_BIN(UUID());
END;
