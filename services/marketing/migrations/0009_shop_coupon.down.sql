ALTER TABLE user_coupon DROP KEY idx_template_used, DROP KEY idx_template_created;
ALTER TABLE coupon_template DROP KEY idx_shop_coupon;
