-- 买家在若干活动商品上最近一次预约（ListMyFlashReservations：user_id + act_sku_id IN + created_at 倒序）。
ALTER TABLE flash_reservation ADD KEY idx_user_act_time (user_id, act_sku_id, created_at);
-- 可领券按状态、发行方、店铺过滤（ListAvailable）；原 (issuer, status) 没有查询能用上。
ALTER TABLE coupon_template DROP KEY idx_issuer_status, ADD KEY idx_status_issuer_shop (status, issuer, shop_id);
