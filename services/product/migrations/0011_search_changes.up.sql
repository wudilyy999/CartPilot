-- 搜索变更日志与商品事务同提交。先锁住唯一行再分配自增编号，
-- 防止较小编号的慢事务在较大编号已被消费后才提交。
CREATE TABLE search_change_lock (id TINYINT PRIMARY KEY, revision BIGINT NOT NULL DEFAULT 0);
INSERT INTO search_change_lock (id) VALUES (1);
CREATE TABLE search_change (
  seq BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  spu_id BIGINT NOT NULL
);

-- 只跟踪公开索引投影依赖的字段；待审稿不直接写入索引。
CREATE TRIGGER search_spu_insert AFTER INSERT ON spu FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (NEW.id);
END;

CREATE TRIGGER search_spu_update AFTER UPDATE ON spu FOR EACH ROW
BEGIN
  IF NOT (OLD.shop_id <=> NEW.shop_id)
     OR NOT (OLD.category_id <=> NEW.category_id)
     OR NOT (CAST(OLD.title AS BINARY) <=> CAST(NEW.title AS BINARY))
     OR NOT (CAST(OLD.brand AS BINARY) <=> CAST(NEW.brand AS BINARY))
     OR NOT (CAST(OLD.subtitle AS BINARY) <=> CAST(NEW.subtitle AS BINARY))
     OR NOT (CAST(OLD.status AS BINARY) <=> CAST(NEW.status AS BINARY))
     OR NOT (OLD.rating_avg <=> NEW.rating_avg)
     OR NOT (OLD.sales_count <=> NEW.sales_count)
     OR NOT (CAST(OLD.source AS BINARY) <=> CAST(NEW.source AS BINARY))
     OR NOT (OLD.created_at <=> NEW.created_at) THEN
    UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
    INSERT INTO search_change (spu_id) VALUES (NEW.id);
  END IF;
END;

CREATE TRIGGER search_spu_delete AFTER DELETE ON spu FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (OLD.id);
END;

CREATE TRIGGER search_sku_insert AFTER INSERT ON sku FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (NEW.spu_id);
END;

CREATE TRIGGER search_sku_update AFTER UPDATE ON sku FOR EACH ROW
BEGIN
  IF NOT (OLD.spu_id <=> NEW.spu_id)
     OR NOT (OLD.price_cents <=> NEW.price_cents)
     OR NOT (CAST(OLD.status AS BINARY) <=> CAST(NEW.status AS BINARY))
     OR NOT (OLD.available <=> NEW.available) THEN
    UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
    INSERT INTO search_change (spu_id) SELECT OLD.spu_id UNION SELECT NEW.spu_id;
  END IF;
END;

CREATE TRIGGER search_sku_delete AFTER DELETE ON sku FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (OLD.spu_id);
END;

CREATE TRIGGER search_spu_detail_insert AFTER INSERT ON spu_detail FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (NEW.spu_id);
END;

CREATE TRIGGER search_spu_detail_update AFTER UPDATE ON spu_detail FOR EACH ROW
BEGIN
  IF NOT (OLD.spu_id <=> NEW.spu_id)
     OR NOT (OLD.attributes <=> NEW.attributes) THEN
    UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
    INSERT INTO search_change (spu_id) SELECT OLD.spu_id UNION SELECT NEW.spu_id;
  END IF;
END;

CREATE TRIGGER search_spu_detail_delete AFTER DELETE ON spu_detail FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) VALUES (OLD.spu_id);
END;

CREATE TRIGGER search_shop_insert AFTER INSERT ON shop FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE shop_id=NEW.id;
END;

CREATE TRIGGER search_shop_update AFTER UPDATE ON shop FOR EACH ROW
BEGIN
  IF NOT (CAST(OLD.status AS BINARY) <=> CAST(NEW.status AS BINARY)) THEN
    UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
    INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE shop_id=NEW.id;
  END IF;
END;

CREATE TRIGGER search_shop_delete AFTER DELETE ON shop FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE shop_id=OLD.id;
END;

CREATE TRIGGER search_category_insert AFTER INSERT ON category FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE category_id=NEW.id;
END;

CREATE TRIGGER search_category_update AFTER UPDATE ON category FOR EACH ROW
BEGIN
  IF NOT (CAST(OLD.name AS BINARY) <=> CAST(NEW.name AS BINARY))
     OR NOT (CAST(OLD.path AS BINARY) <=> CAST(NEW.path AS BINARY))
     OR NOT (OLD.attribute_template <=> NEW.attribute_template) THEN
    UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
    INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE category_id=NEW.id;
  END IF;
END;

CREATE TRIGGER search_category_delete AFTER DELETE ON category FOR EACH ROW
BEGIN
  UPDATE search_change_lock SET revision=revision+1 WHERE id=1;
  INSERT INTO search_change (spu_id) SELECT id FROM spu WHERE category_id=OLD.id;
END;
