ALTER TABLE flash_activity_sku
  ADD COLUMN request_id VARBINARY(64) NULL,
  ADD COLUMN decision VARCHAR(16) NULL,
  ADD COLUMN reject_reason VARCHAR(512) NOT NULL DEFAULT '',
  ADD COLUMN sku_title VARCHAR(200) NOT NULL DEFAULT '',
  ADD COLUMN spec_label TEXT NULL,
  ADD COLUMN image TEXT NULL,
  ADD COLUMN price_cents BIGINT NULL,
  ADD COLUMN shop_name VARCHAR(128) NOT NULL DEFAULT '',
  ADD COLUMN registered_sku BIGINT GENERATED ALWAYS AS
    (IF(status='rejected' OR (status='ended' AND decision <=> 'rejected'),NULL,sku_id)) STORED,
  DROP INDEX uk_session_sku,
  ADD UNIQUE KEY uk_open_registration (session_id,registered_sku),
  ADD UNIQUE KEY uk_registration_request (request_id),
  ADD KEY idx_shop_registration (shop_id,id),
  ADD KEY idx_session_registration (session_id,id);

UPDATE flash_activity_sku SET decision='approved' WHERE status IN ('approved','active','frozen') OR warm_started;
