-- 旧版本可能已登记承运商签收，但仍在等待买家填单。
UPDATE aftersale a JOIN return_delivery d ON d.as_no=a.as_no
SET a.return_carrier=d.carrier,a.return_waybill_no=d.waybill_no,a.deadline_at=DATE_ADD(d.delivered_at,INTERVAL 7 DAY),
    a.status='returned',a.updated_at=UTC_TIMESTAMP(3)
WHERE a.status='returning' AND d.delivered_at IS NOT NULL;
