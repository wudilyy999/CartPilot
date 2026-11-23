-- 秒杀预约的失败原因（docs/platform/08 §4.4）：与 consumed_message 结局登记同事务写入，
-- 供营销用 GetFlashOutcome 核实排队过久的预约。与 consumed_message 一样每个物理库一张。
CREATE TABLE flash_failure (
  reservation_id VARCHAR(64) NOT NULL PRIMARY KEY,
  reason VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NOT NULL
);
