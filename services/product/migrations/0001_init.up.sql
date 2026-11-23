-- product_db（docs/platform/09 §3）：类目、SPU/SKU、属性、评价与收藏。
CREATE TABLE category (
  id BIGINT PRIMARY KEY,
  parent_id BIGINT NOT NULL DEFAULT 0,
  level TINYINT NOT NULL,
  name VARCHAR(64) NOT NULL,
  tagline VARCHAR(128) NOT NULL DEFAULT '',
  path VARCHAR(255) NOT NULL DEFAULT '',
  sort INT NOT NULL DEFAULT 0,
  KEY idx_parent (parent_id, sort)
);

CREATE TABLE shop (
  id BIGINT PRIMARY KEY,
  owner_id BIGINT NOT NULL,
  name VARCHAR(64) NOT NULL,
  wordmark VARCHAR(16) NOT NULL DEFAULT '',
  intro VARCHAR(512) NOT NULL DEFAULT '',
  rating DECIMAL(2,1) NOT NULL DEFAULT 5.0,
  followers INT NOT NULL DEFAULT 0,
  status VARCHAR(16) NOT NULL DEFAULT 'active',
  opened_at DATETIME(3) NOT NULL,
  KEY idx_owner (owner_id)
);

CREATE TABLE spu (
  id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  category_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  brand VARCHAR(64) NOT NULL DEFAULT '',
  subtitle VARCHAR(200) NOT NULL DEFAULT '',
  main_image VARCHAR(255) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'on_sale',
  sales_count INT NOT NULL DEFAULT 0,
  rating_avg DECIMAL(2,1) NOT NULL DEFAULT 0.0,
  rating_count INT NOT NULL DEFAULT 0,
  version BIGINT NOT NULL DEFAULT 1,
  source VARCHAR(16) NOT NULL DEFAULT 'featured',
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  KEY idx_shop (shop_id, status),
  KEY idx_cat (category_id, status),
  KEY idx_sales (sales_count)
);

CREATE TABLE spu_detail (
  spu_id BIGINT PRIMARY KEY,
  images JSON NOT NULL,
  description VARCHAR(2048) NOT NULL DEFAULT '',
  highlights JSON NOT NULL,
  attributes JSON NOT NULL,
  spec_dims JSON NOT NULL
);

CREATE TABLE sku (
  id BIGINT PRIMARY KEY,
  spu_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  spec JSON NOT NULL,
  spec_digest VARCHAR(128) NOT NULL,
  price_cents INT NOT NULL,
  original_price_cents INT NOT NULL DEFAULT 0,
  available INT NOT NULL DEFAULT 0,
  weight_g INT NOT NULL DEFAULT 0,
  code VARCHAR(64) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'active',
  UNIQUE KEY uk_spec (spu_id, spec_digest),
  KEY idx_spu (spu_id),
  KEY idx_active_price (status, price_cents, spu_id)
);

CREATE TABLE review (
  id BIGINT PRIMARY KEY,
  spu_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  buyer_id BIGINT NOT NULL,
  rating TINYINT NOT NULL,
  content VARCHAR(1000) NOT NULL DEFAULT '',
  images JSON NOT NULL,
  anonymous TINYINT NOT NULL DEFAULT 0,
  reply VARCHAR(500) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'visible',
  created_at DATETIME(3) NOT NULL,
  KEY idx_spu (spu_id, created_at)
);

CREATE TABLE favorite (
  user_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  price_at_fav_cents INT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (user_id, spu_id),
  KEY idx_user (user_id, created_at)
);
