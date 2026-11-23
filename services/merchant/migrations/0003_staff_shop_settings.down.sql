DROP TABLE return_address;
ALTER TABLE shipping_template DROP COLUMN name;
ALTER TABLE shop DROP COLUMN pending_name, DROP COLUMN intro, DROP COLUMN wordmark;
ALTER TABLE merchant_application
  DROP COLUMN submitted_at, DROP COLUMN license_images, DROP COLUMN apply_category_ids,
  DROP COLUMN shop_name, DROP COLUMN contact_phone;
ALTER TABLE merchant_account
  DROP COLUMN last_login_at, DROP COLUMN locked_until, DROP COLUMN failed_logins,
  DROP COLUMN phone_cipher, DROP COLUMN name;
