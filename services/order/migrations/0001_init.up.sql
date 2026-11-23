-- order_db：64 个逻辑分片（单库多表，部署可拆为 2 库 x 32 表，docs/platform/09 sec7）。

CREATE TABLE `trade_00` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_00` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_00` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_00` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_01` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_01` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_01` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_01` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_02` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_02` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_02` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_02` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_03` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_03` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_03` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_03` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_04` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_04` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_04` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_04` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_05` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_05` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_05` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_05` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_06` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_06` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_06` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_06` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_07` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_07` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_07` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_07` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_08` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_08` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_08` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_08` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_09` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_09` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_09` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_09` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_10` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_10` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_10` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_10` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_11` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_11` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_11` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_11` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_12` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_12` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_12` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_12` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_13` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_13` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_13` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_13` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_14` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_14` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_14` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_14` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_15` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_15` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_15` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_15` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_16` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_16` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_16` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_16` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_17` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_17` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_17` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_17` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_18` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_18` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_18` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_18` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_19` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_19` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_19` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_19` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_20` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_20` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_20` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_20` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_21` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_21` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_21` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_21` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_22` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_22` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_22` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_22` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_23` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_23` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_23` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_23` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_24` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_24` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_24` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_24` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_25` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_25` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_25` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_25` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_26` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_26` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_26` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_26` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_27` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_27` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_27` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_27` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_28` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_28` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_28` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_28` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_29` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_29` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_29` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_29` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_30` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_30` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_30` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_30` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_31` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_31` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_31` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_31` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_32` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_32` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_32` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_32` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_33` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_33` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_33` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_33` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_34` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_34` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_34` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_34` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_35` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_35` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_35` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_35` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_36` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_36` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_36` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_36` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_37` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_37` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_37` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_37` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_38` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_38` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_38` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_38` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_39` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_39` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_39` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_39` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_40` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_40` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_40` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_40` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_41` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_41` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_41` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_41` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_42` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_42` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_42` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_42` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_43` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_43` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_43` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_43` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_44` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_44` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_44` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_44` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_45` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_45` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_45` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_45` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_46` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_46` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_46` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_46` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_47` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_47` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_47` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_47` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_48` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_48` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_48` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_48` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_49` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_49` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_49` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_49` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_50` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_50` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_50` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_50` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_51` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_51` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_51` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_51` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_52` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_52` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_52` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_52` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_53` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_53` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_53` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_53` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_54` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_54` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_54` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_54` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_55` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_55` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_55` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_55` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_56` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_56` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_56` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_56` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_57` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_57` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_57` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_57` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_58` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_58` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_58` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_58` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_59` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_59` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_59` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_59` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_60` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_60` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_60` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_60` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_61` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_61` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_61` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_61` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_62` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_62` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_62` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_62` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);

CREATE TABLE `trade_63` (
  trade_no VARCHAR(32) PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  total_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  pay_deadline DATETIME(3) NOT NULL,
  idempotency_key VARCHAR(64) NOT NULL,
  source VARCHAR(16) NOT NULL DEFAULT 'cart',
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_idem (buyer_id, idempotency_key),
  KEY idx_status_deadline (status, pay_deadline)
);
CREATE TABLE `shop_order_63` (
  order_no VARCHAR(32) PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  shop_id BIGINT NOT NULL,
  status VARCHAR(20) NOT NULL,
  aftersale_status VARCHAR(20) NOT NULL DEFAULT 'none',
  item_cents BIGINT NOT NULL,
  discount_cents BIGINT NOT NULL DEFAULT 0,
  shipping_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_cents BIGINT NOT NULL DEFAULT 0,
  receiver JSON NOT NULL,
  remark VARCHAR(255) NOT NULL DEFAULT '',
  paid_at DATETIME(3) NULL,
  shipped_at DATETIME(3) NULL,
  completed_at DATETIME(3) NULL,
  auto_confirm_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_buyer (buyer_id, status, created_at),
  KEY idx_trade (trade_no)
);
CREATE TABLE `order_item_63` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  buyer_id BIGINT NOT NULL,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  title VARCHAR(200) NOT NULL,
  spec VARCHAR(200) NOT NULL DEFAULT '',
  image VARCHAR(255) NOT NULL DEFAULT '',
  price_cents BIGINT NOT NULL,
  quantity INT NOT NULL,
  discount_alloc_cents BIGINT NOT NULL DEFAULT 0,
  pay_cents BIGINT NOT NULL,
  commission_rate_bp INT NOT NULL DEFAULT 0,
  stock_source VARCHAR(16) NOT NULL DEFAULT 'normal',
  KEY idx_order (order_no)
);
CREATE TABLE `order_status_log_63` (
  id BIGINT PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  from_status VARCHAR(20) NOT NULL,
  to_status VARCHAR(20) NOT NULL,
  actor VARCHAR(24) NOT NULL,
  reason VARCHAR(255) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);
