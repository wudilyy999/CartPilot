ALTER TABLE flash_session DROP KEY uk_flash_operation, DROP COLUMN operation_id, DROP COLUMN campaign_title;
ALTER TABLE coupon_template DROP KEY idx_issuer_id, DROP KEY uk_coupon_operation, DROP COLUMN operation_id, DROP COLUMN campaign_title;
