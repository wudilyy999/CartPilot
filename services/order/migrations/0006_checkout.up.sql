-- 结算下单：店铺名快照、平台券补贴、优惠明细；收货人改存加密密文（docs/platform/09 §7）。
ALTER TABLE `shop_order_00` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_00` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_01` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_01` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_02` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_02` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_03` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_03` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_04` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_04` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_05` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_05` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_06` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_06` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_07` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_07` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_08` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_08` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_09` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_09` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_10` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_10` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_11` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_11` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_12` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_12` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_13` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_13` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_14` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_14` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_15` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_15` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_16` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_16` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_17` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_17` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_18` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_18` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_19` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_19` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_20` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_20` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_21` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_21` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_22` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_22` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_23` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_23` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_24` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_24` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_25` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_25` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_26` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_26` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_27` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_27` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_28` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_28` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_29` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_29` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_30` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_30` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_31` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_31` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_32` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_32` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_33` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_33` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_34` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_34` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_35` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_35` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_36` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_36` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_37` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_37` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_38` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_38` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_39` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_39` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_40` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_40` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_41` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_41` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_42` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_42` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_43` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_43` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_44` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_44` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_45` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_45` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_46` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_46` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_47` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_47` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_48` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_48` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_49` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_49` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_50` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_50` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_51` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_51` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_52` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_52` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_53` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_53` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_54` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_54` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_55` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_55` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_56` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_56` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_57` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_57` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_58` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_58` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_59` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_59` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_60` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_60` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_61` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_61` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_62` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_62` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
ALTER TABLE `shop_order_63` ADD COLUMN shop_name VARCHAR(64) NOT NULL DEFAULT '' AFTER shop_id, ADD COLUMN platform_subsidy_cents BIGINT NOT NULL DEFAULT 0 AFTER discount_cents, MODIFY receiver VARBINARY(1024) NOT NULL;
CREATE TABLE `order_discount_63` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  kind VARCHAR(16) NOT NULL,             -- shop_coupon / platform_coupon
  template_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  KEY idx_order (order_no)
);
