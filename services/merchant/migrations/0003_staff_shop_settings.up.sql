-- 商家员工登录（失败锁定）、入驻申请补充字段、店铺资料、运费模板名称与退货地址（docs/platform/05 §1、§10）。
ALTER TABLE merchant_account
  ADD COLUMN name VARCHAR(32) NOT NULL DEFAULT '' AFTER id,
  ADD COLUMN phone_cipher VARBINARY(128) NULL AFTER phone_digest,
  ADD COLUMN failed_logins INT NOT NULL DEFAULT 0 AFTER password_hash,
  ADD COLUMN locked_until DATETIME(3) NULL AFTER failed_logins,
  ADD COLUMN last_login_at DATETIME(3) NULL AFTER locked_until;

ALTER TABLE merchant_application
  ADD COLUMN contact_phone VARCHAR(32) NOT NULL DEFAULT '' AFTER contact,
  ADD COLUMN shop_name VARCHAR(128) NOT NULL DEFAULT '' AFTER contact_phone,
  ADD COLUMN apply_category_ids JSON NULL AFTER shop_name,
  ADD COLUMN license_images JSON NULL AFTER apply_category_ids,
  ADD COLUMN submitted_at DATETIME(3) NULL AFTER license_images;

ALTER TABLE shop
  ADD COLUMN wordmark VARCHAR(16) NOT NULL DEFAULT '' AFTER name,
  ADD COLUMN intro VARCHAR(512) NOT NULL DEFAULT '' AFTER wordmark,
  ADD COLUMN pending_name VARCHAR(128) NOT NULL DEFAULT '' AFTER intro;

ALTER TABLE shipping_template ADD COLUMN name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id;

CREATE TABLE return_address (
  id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  receiver VARCHAR(32) NOT NULL,
  phone VARCHAR(32) NOT NULL,
  region VARCHAR(64) NOT NULL,
  detail VARCHAR(128) NOT NULL,
  is_default TINYINT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  KEY idx_shop (shop_id, id)
);
