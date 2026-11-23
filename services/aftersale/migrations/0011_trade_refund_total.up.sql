-- 暂停售后写者后执行，纳入升级前已成功的部分退款。
CREATE TABLE trade_refund_total (
  trade_no VARCHAR(32) PRIMARY KEY,
  refunded_cents BIGINT NOT NULL
);
INSERT INTO trade_refund_total(trade_no,refunded_cents)
SELECT trade_no,SUM(amount_cents) FROM aftersale WHERE status='refunded' AND trade_no<>'' GROUP BY trade_no;
