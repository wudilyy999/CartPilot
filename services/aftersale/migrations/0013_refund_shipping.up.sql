ALTER TABLE aftersale ADD COLUMN shipping_refund_cents BIGINT NOT NULL DEFAULT 0;
-- 已成功退款与已创建 Saga 的商品金额只计一次，保留旧 Saga 的原资金载荷。
CREATE TABLE order_refund_goods (
 order_no VARCHAR(32) PRIMARY KEY,
 goods_cents BIGINT NOT NULL
);
INSERT INTO order_refund_goods(order_no,goods_cents)
 SELECT a.order_no,SUM(a.amount_cents) FROM aftersale a
 WHERE a.status='refunded' OR EXISTS (SELECT 1 FROM refund_saga r WHERE r.as_no=a.as_no)
 GROUP BY a.order_no;
