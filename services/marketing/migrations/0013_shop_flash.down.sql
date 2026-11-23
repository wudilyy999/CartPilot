-- 同场同规格存在重新报名时，旧唯一键会拒绝回滚，须先归档多次报名记录。
ALTER TABLE flash_activity_sku ADD UNIQUE KEY uk_session_sku (session_id,sku_id),
  DROP INDEX idx_session_registration, DROP INDEX idx_shop_registration, DROP INDEX uk_registration_request, DROP INDEX uk_open_registration,
  DROP COLUMN registered_sku, DROP COLUMN shop_name, DROP COLUMN price_cents, DROP COLUMN image, DROP COLUMN spec_label,
  DROP COLUMN sku_title, DROP COLUMN reject_reason, DROP COLUMN decision, DROP COLUMN request_id;
