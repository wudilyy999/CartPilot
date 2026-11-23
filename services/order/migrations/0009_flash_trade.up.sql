-- 秒杀预约 → 交易号（docs/platform/08 §4.4）：同一预约每次投递都用同一交易号，库存预占按交易号去重，
-- 重投（上次预占已提交但响应超时、并发投递）命中原预占而不重复占用活动池。与 consumed_message 一样每个物理库一张。
CREATE TABLE flash_trade (
  reservation_id VARCHAR(64) NOT NULL PRIMARY KEY,
  trade_no VARCHAR(32) NOT NULL,
  created_at DATETIME(3) NOT NULL
);
