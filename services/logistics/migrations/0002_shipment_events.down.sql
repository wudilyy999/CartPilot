-- 旧模型无法表达跨承运商同号轨迹，回滚前必须排除这类数据。
DROP TEMPORARY TABLE IF EXISTS logistics_migration_guard;
CREATE TEMPORARY TABLE logistics_migration_guard (
  invalid_count BIGINT NOT NULL,
  CONSTRAINT legacy_tracking_requires_exactly_one_shipment CHECK (invalid_count = 0)
);
INSERT INTO logistics_migration_guard
SELECT COUNT(*) FROM tracking_event e JOIN shipment s ON s.id=e.shipment_id
WHERE (SELECT COUNT(*) FROM shipment other WHERE other.waybill_no=s.waybill_no) <> 1;
DROP TEMPORARY TABLE logistics_migration_guard;
ALTER TABLE tracking_event ADD COLUMN waybill_no VARCHAR(64) NULL;
UPDATE tracking_event e JOIN shipment s ON s.id=e.shipment_id SET e.waybill_no=s.waybill_no;
ALTER TABLE tracking_event
  MODIFY waybill_no VARCHAR(64) NOT NULL,
  DROP INDEX uk_shipment_time_code,
  DROP COLUMN shipment_id,
  ADD UNIQUE KEY uk_waybill_time_code (waybill_no, event_time, event_code),
  ADD KEY idx_waybill_time (waybill_no, event_time);
ALTER TABLE shipment DROP COLUMN last_event_time;
