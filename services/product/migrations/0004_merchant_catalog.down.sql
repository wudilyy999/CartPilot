DROP TABLE price_change_log;
DROP TABLE spu_draft;
ALTER TABLE spu
  DROP KEY idx_shop_status_updated,
  ADD KEY idx_shop (shop_id, status),
  DROP COLUMN shipping_template_id,
  DROP COLUMN reject_reason;
ALTER TABLE category DROP COLUMN attribute_template;
