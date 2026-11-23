ALTER TABLE coupon_template DROP KEY idx_status_issuer_shop, ADD KEY idx_issuer_status (issuer, status);
ALTER TABLE flash_reservation DROP KEY idx_user_act_time;
