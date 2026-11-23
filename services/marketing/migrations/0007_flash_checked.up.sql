-- 排队过久的秒杀预约最近一次向订单服务核实的时间（docs/platform/08 §4.4）：订单服务没有处理过时重发 reserved，
-- 每条预约每 2 分钟最多核实一次。
ALTER TABLE flash_reservation ADD COLUMN checked_at DATETIME(3) NULL AFTER created_at;
