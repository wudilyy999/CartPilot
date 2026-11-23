-- 库存服务拒绝划拨（可售不足、店铺不符等）时活动转为终态 rejected，reason 记库存服务返回的错误码。
ALTER TABLE flash_activity_sku ADD COLUMN reason VARCHAR(64) NOT NULL DEFAULT '' AFTER status;
