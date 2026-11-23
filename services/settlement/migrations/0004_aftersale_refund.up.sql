-- 售后退款资金（docs/platform/08 §5.2、§6.1）：按订单是否已完成入账选择出账账户。
-- order_ledger 是订单维度的锁：订单完成入账、售后退款冻结都先锁这一行，二者先后顺序任意、并发也只计一次。
-- 是否已入账以 journal_batch 中该订单的 order_completed 批次为准，迁移前已入账的订单无需回填。
CREATE TABLE order_ledger (
  order_no VARCHAR(32) PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  settle_payload VARCHAR(64) NOT NULL DEFAULT '',   -- 入账请求的实付/补贴/佣金，重复消费按此比对；迁移前入账的订单为空，按分录内容指纹比对
  refunded_cents BIGINT NOT NULL DEFAULT 0,         -- 入账前从平台收款清算转出的退款合计，入账时从商家部分扣除
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL
);

-- 每张售后单的退款资金来源，冻结时确定：platform = 订单未入账，从平台收款清算转入退款清算；
-- merchant = 订单已入账，冻结商家待结算（不足部分冻结可提现）。出账按来源记账。
CREATE TABLE aftersale_refund (
  as_no VARCHAR(32) PRIMARY KEY,
  order_no VARCHAR(32) NOT NULL,
  shop_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  source VARCHAR(16) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_order (order_no)
);
