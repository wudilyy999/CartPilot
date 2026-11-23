-- 在 READ COMMITTED 下，对尚无支付单的交易也能取得稳定的行锁。
CREATE TABLE trade_payment_lock (
  trade_no VARCHAR(32) PRIMARY KEY
);
