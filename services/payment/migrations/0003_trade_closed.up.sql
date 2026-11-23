-- 交易已关单标记（docs/platform/08 §2.4）：消费 order.closed 时写入；
-- 发起支付与回调据此识别关单后到达的请求，覆盖关单与新建支付单并发留下的支付中单。
CREATE TABLE trade_closed (
  trade_no VARCHAR(32) PRIMARY KEY,
  closed_at DATETIME(3) NOT NULL
);
