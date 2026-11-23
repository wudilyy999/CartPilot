ALTER TABLE coupon_template
  ADD COLUMN campaign_title VARCHAR(80) NULL,
  ADD COLUMN operation_id VARCHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD UNIQUE KEY uk_coupon_operation (operation_id),
  ADD KEY idx_issuer_id (issuer, id);

ALTER TABLE flash_session
  ADD COLUMN campaign_title VARCHAR(80) NULL,
  ADD COLUMN operation_id VARCHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD UNIQUE KEY uk_flash_operation (operation_id);
