-- 先按本店规格和确认类型定位，再按确认时间做范围查询；件数列覆盖聚合，避免回表。
ALTER TABLE stock_ledger ADD KEY idx_sku_biz_time_sold (sku_id, biz_type, created_at, delta_sold);
