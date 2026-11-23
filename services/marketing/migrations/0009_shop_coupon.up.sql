ALTER TABLE coupon_template ADD KEY idx_shop_coupon (shop_id, issuer, id);
ALTER TABLE user_coupon ADD KEY idx_template_created (template_id, created_at),
  ADD KEY idx_template_used (template_id, status, updated_at);
