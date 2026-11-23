-- 修正旧逻辑遗留：已有签收轨迹但停在非终态的运单，转为签收终态，签收时间取最早一次签收轨迹。
-- 历史漏发的 logistics.delivered 事件不在迁移中补发，需按运营核对结果人工处理。
UPDATE shipment s JOIN (
  SELECT shipment_id, MIN(event_time) AS signed_at FROM tracking_event WHERE event_code='delivered' GROUP BY shipment_id
) e ON e.shipment_id=s.id
SET s.status='delivered', s.delivered_at=COALESCE(LEAST(e.signed_at, s.delivered_at), e.signed_at), s.updated_at=UTC_TIMESTAMP(3)
WHERE s.status<>'delivered' OR s.delivered_at IS NULL OR s.delivered_at>e.signed_at;
