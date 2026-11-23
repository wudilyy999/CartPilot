-- 员工限额跨店铺，放在订单分片 00 所在物理库。审计不保存收件资料。
CREATE TABLE order_receiver_quota (
  staff_id BIGINT NOT NULL,
  quota_day DATE NOT NULL,
  used SMALLINT UNSIGNED NOT NULL DEFAULT 0,
  PRIMARY KEY (staff_id, quota_day)
);

CREATE TABLE order_receiver_audit (
  staff_id BIGINT NOT NULL,
  quota_day DATE NOT NULL,
  request_key CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  request_id CHAR(24) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  shop_id BIGINT NOT NULL,
  order_no VARCHAR(32) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (staff_id, quota_day, request_key),
  KEY idx_order_receiver_audit (shop_id, order_no, created_at)
);
