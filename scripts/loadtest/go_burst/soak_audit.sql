-- 轮次前缀仅用于下单幂等键。预占记录、reserve 与 release 流水均使用真实交易号。
WITH scoped AS (
    SELECT trade_no, status FROM order_db_0.trade_{shard}
    WHERE buyer_id >= ? AND buyer_id < ? AND idempotency_key LIKE ?
), expected AS (
    SELECT o.trade_no, i.sku_id, SUM(i.quantity) AS qty
    FROM scoped t
    JOIN order_db_0.shop_order_{shard} o ON o.trade_no=t.trade_no
    JOIN order_db_0.order_item_{shard} i ON i.order_no=o.order_no
    GROUP BY o.trade_no, i.sku_id
), sku_keys AS (
    SELECT trade_no, sku_id FROM expected
    UNION
    SELECT r.trade_no, r.sku_id FROM scoped t
    JOIN inventory_db.stock_reservation r ON r.trade_no=t.trade_no
    UNION
    SELECT l.biz_no, l.sku_id FROM scoped t
    JOIN inventory_db.stock_ledger l ON l.biz_no=t.trade_no AND l.biz_type IN ('reserve','release')
)
SELECT t.trade_no, t.status, COALESCE(k.sku_id,0), COALESCE(e.qty,0),
       COALESCE(r.quantity,0), COALESCE(r.status,0),
       COALESCE(v.delta_available,0), COALESCE(v.delta_reserved,0), COALESCE(v.delta_sold,0),
       COALESCE(l.delta_available,0), COALESCE(l.delta_reserved,0), COALESCE(l.delta_sold,0)
FROM scoped t
LEFT JOIN sku_keys k ON k.trade_no=t.trade_no
LEFT JOIN expected e ON e.trade_no=t.trade_no AND e.sku_id=k.sku_id
LEFT JOIN inventory_db.stock_reservation r ON r.trade_no=t.trade_no AND r.sku_id=k.sku_id
LEFT JOIN inventory_db.stock_ledger v ON v.biz_no=t.trade_no AND v.sku_id=k.sku_id AND v.biz_type='reserve'
LEFT JOIN inventory_db.stock_ledger l ON l.biz_no=t.trade_no AND l.sku_id=k.sku_id AND l.biz_type='release'
ORDER BY t.trade_no, k.sku_id
