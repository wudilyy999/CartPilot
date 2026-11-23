-- 停止旧版写者后升级；归属不唯一时在改表前失败，需人工核实原始承运商事实。
DROP TEMPORARY TABLE IF EXISTS logistics_migration_guard;
CREATE TEMPORARY TABLE logistics_migration_guard (
  invalid_count BIGINT NOT NULL,
  CONSTRAINT legacy_tracking_requires_exactly_one_shipment CHECK (invalid_count = 0)
);
INSERT INTO logistics_migration_guard
SELECT COUNT(*) FROM (
  SELECT e.id FROM tracking_event e LEFT JOIN shipment s ON s.waybill_no=e.waybill_no
  GROUP BY e.id HAVING COUNT(s.id) <> 1
) invalid_events;
DROP TEMPORARY TABLE logistics_migration_guard;

ALTER TABLE shipment ADD COLUMN last_event_time DATETIME(3) NULL;
ALTER TABLE tracking_event ADD COLUMN shipment_id BIGINT NULL;
UPDATE tracking_event e JOIN shipment s ON s.waybill_no=e.waybill_no SET e.shipment_id=s.id;
ALTER TABLE tracking_event
  MODIFY shipment_id BIGINT NOT NULL,
  DROP INDEX uk_waybill_time_code,
  DROP INDEX idx_waybill_time,
  DROP COLUMN waybill_no,
  ADD UNIQUE KEY uk_shipment_time_code (shipment_id, event_time, event_code);
UPDATE shipment s JOIN (
  SELECT shipment_id, MAX(event_time) AS last_at, MIN(CASE WHEN event_code='delivered' THEN event_time END) AS signed_at
  FROM tracking_event GROUP BY shipment_id
) e ON e.shipment_id=s.id
SET s.last_event_time=e.last_at, s.delivered_at=CASE WHEN s.status='delivered' THEN e.signed_at ELSE NULL END;
