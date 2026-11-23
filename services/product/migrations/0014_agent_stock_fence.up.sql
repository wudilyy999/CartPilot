-- 库存确认期间保护已经核对的商品事实。原库存回执终态后才释放。
CREATE TABLE product_agent_stock_fence (
  shop_id BIGINT NOT NULL,
  staff_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) NOT NULL,
  adjustment JSON NOT NULL,
  reconcile_at DATETIME(3) NOT NULL,
  PRIMARY KEY (shop_id,staff_id,proposal_id),
  KEY idx_reconcile (reconcile_at)
);
CREATE TABLE product_agent_stock_fence_item (
  spu_id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  staff_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  FOREIGN KEY (shop_id,staff_id,proposal_id) REFERENCES product_agent_stock_fence(shop_id,staff_id,proposal_id) ON DELETE CASCADE
);
CREATE TRIGGER agent_stock_spu_update BEFORE UPDATE ON spu FOR EACH ROW
BEGIN
  IF (OLD.version<>NEW.version OR OLD.shop_id<>NEW.shop_id OR NOT (CAST(OLD.title AS BINARY)<=>CAST(NEW.title AS BINARY)) OR OLD.status<>NEW.status)
     AND EXISTS (SELECT 1 FROM product_agent_stock_fence_item WHERE spu_id=OLD.id) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='AGENT_STOCK_FENCE_PENDING';
  END IF;
END;
CREATE TRIGGER agent_stock_spu_delete BEFORE DELETE ON spu FOR EACH ROW
BEGIN
  IF EXISTS (SELECT 1 FROM product_agent_stock_fence_item WHERE spu_id=OLD.id) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='AGENT_STOCK_FENCE_PENDING';
  END IF;
END;
CREATE TRIGGER agent_stock_sku_update BEFORE UPDATE ON sku FOR EACH ROW
BEGIN
  IF (OLD.spu_id<>NEW.spu_id OR OLD.shop_id<>NEW.shop_id OR OLD.status<>NEW.status OR NOT (OLD.spec<=>NEW.spec))
     AND EXISTS (SELECT 1 FROM product_agent_stock_fence_item WHERE spu_id=OLD.spu_id OR spu_id=NEW.spu_id) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='AGENT_STOCK_FENCE_PENDING';
  END IF;
END;
CREATE TRIGGER agent_stock_sku_delete BEFORE DELETE ON sku FOR EACH ROW
BEGIN
  IF EXISTS (SELECT 1 FROM product_agent_stock_fence_item WHERE spu_id=OLD.spu_id) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='AGENT_STOCK_FENCE_PENDING';
  END IF;
END;
CREATE TRIGGER agent_stock_detail_update BEFORE UPDATE ON spu_detail FOR EACH ROW
BEGIN
  IF NOT (OLD.spec_dims<=>NEW.spec_dims) AND EXISTS (SELECT 1 FROM product_agent_stock_fence_item WHERE spu_id=OLD.spu_id) THEN
    SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='AGENT_STOCK_FENCE_PENDING';
  END IF;
END;
