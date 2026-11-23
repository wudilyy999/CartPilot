-- settlement_db：复式记账账户与分录（docs/platform/09 §11、08 §6）。
CREATE TABLE account (
  id BIGINT PRIMARY KEY,
  owner_type VARCHAR(16) NOT NULL,     -- platform / merchant / buyer
  owner_id BIGINT NOT NULL,
  type VARCHAR(32) NOT NULL,           -- buyer_paid_clearing / merchant_pending / ...
  balance_cents BIGINT NOT NULL DEFAULT 0,
  version BIGINT NOT NULL DEFAULT 0,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_owner_type (owner_type, owner_id, type)
);

CREATE TABLE journal_entry (
  id BIGINT PRIMARY KEY,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) NOT NULL,
  entry_seq INT NOT NULL,
  debit_account BIGINT NOT NULL,
  credit_account BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_biz (biz_type, biz_no, entry_seq),
  KEY idx_account_time (debit_account, created_at),
  KEY idx_credit_time (credit_account, created_at)
);

-- 每笔业务的幂等键与载荷指纹，用于重复消费比对。
CREATE TABLE journal_batch (
  id BIGINT PRIMARY KEY,
  biz_type VARCHAR(32) NOT NULL,
  biz_no VARCHAR(64) NOT NULL,
  fingerprint VARCHAR(1024) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_biz (biz_type, biz_no)
);

CREATE TABLE withdrawal (
  id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  status VARCHAR(16) NOT NULL,         -- frozen / paid
  idempotency_key VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_shop_idem (shop_id, idempotency_key)
);
