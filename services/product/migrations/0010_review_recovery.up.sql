ALTER TABLE spu
  ADD COLUMN catalog_rating_avg DECIMAL(2,1) NOT NULL DEFAULT 0.0,
  ADD COLUMN catalog_rating_count INT NOT NULL DEFAULT 0,
  ADD COLUMN rating_review_points BIGINT NOT NULL DEFAULT 0;

START TRANSACTION;

-- legacy_hidden 是旧版 0009 的标记。订单行或审核、幂等数据存在时不恢复。
UPDATE review SET status='visible'
WHERE CAST(status AS BINARY)='legacy_hidden'
  AND order_item_id IS NULL AND submission_key IS NULL
  AND reviewer_id IS NULL AND decision_request_id IS NULL
  AND reviewed_at IS NULL AND decision_reason='';

-- 保留目录快照。目录有计数时，只有可归属订单的公开评价可以加到基线。
UPDATE spu
SET catalog_rating_avg=rating_avg, catalog_rating_count=rating_count,
    rating_avg=IF(rating_count=0, 0, rating_avg);

UPDATE spu p
JOIN (
  SELECT spu_id, SUM(rating) AS visible_points, COUNT(*) AS visible_count,
         SUM(IF(order_item_id IS NOT NULL, rating, 0)) AS order_points,
         COUNT(order_item_id) AS order_count
  FROM review
  WHERE status='visible' AND (order_item_id IS NULL OR reviewer_id IS NOT NULL)
  GROUP BY spu_id
) r ON r.spu_id=p.id
SET p.rating_review_points=IF(p.catalog_rating_count=0, r.visible_points, r.order_points),
    p.rating_count=IF(p.catalog_rating_count=0, r.visible_count, p.catalog_rating_count+r.order_count),
    p.rating_avg=IF(p.catalog_rating_count=0, ROUND(r.visible_points/r.visible_count, 1),
      ROUND((p.catalog_rating_avg*p.catalog_rating_count+r.order_points)/(p.catalog_rating_count+r.order_count), 1));

COMMIT;

CREATE TRIGGER spu_save_catalog_rating BEFORE INSERT ON spu FOR EACH ROW
SET NEW.catalog_rating_avg=NEW.rating_avg,
    NEW.catalog_rating_count=NEW.rating_count,
    NEW.rating_avg=IF(NEW.rating_count=0, 0, NEW.rating_avg);

-- 新旧商品服务的裁决都从 pending 改为有审核凭据的 visible。
CREATE TRIGGER review_publish_rating AFTER UPDATE ON review FOR EACH ROW
BEGIN
  IF OLD.status='pending' AND NEW.status='visible' AND
     NEW.order_item_id IS NOT NULL AND NEW.reviewer_id IS NOT NULL THEN
    -- 单表 UPDATE 依赋值顺序使用新点数和计数。商品行锁串行累计同一商品的裁决。
    UPDATE spu
    SET rating_review_points=rating_review_points+NEW.rating,
        rating_count=rating_count+1,
        rating_avg=ROUND((catalog_rating_avg*catalog_rating_count+rating_review_points)/rating_count, 1)
    WHERE id=NEW.spu_id;
    IF ROW_COUNT() <> 1 THEN
      SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='review product not found';
    END IF;
  END IF;
END;
