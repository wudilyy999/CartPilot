CREATE TABLE `cart_item_00` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_01` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_02` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_03` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_04` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_05` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_06` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_07` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_08` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_09` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_10` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_11` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_12` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_13` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_14` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
CREATE TABLE `cart_item_15` (
  user_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL DEFAULT 0,
  shop_id BIGINT NOT NULL DEFAULT 0,
  title VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  quantity INT NOT NULL,
  selected TINYINT NOT NULL DEFAULT 1,
  price_at_add_cents BIGINT NOT NULL,
  valid TINYINT NOT NULL DEFAULT 1,
  added_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, sku_id),
  KEY idx_user (user_id)
);
