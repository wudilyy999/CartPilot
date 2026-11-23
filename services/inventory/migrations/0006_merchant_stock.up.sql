-- 商家库存管理（docs/platform/05 M-INV-01..04）：预警阈值与已提醒标记、已删除规格、店铺维度列表、流水操作人与原因、按规格倒序翻页。
ALTER TABLE sku_stock
  ADD COLUMN alert_threshold INT NOT NULL DEFAULT 10,
  -- 已发布 stock.low 且尚未回到阈值以上；回到阈值以上清零，下次跌破再发布。
  ADD COLUMN low_alerted BOOLEAN NOT NULL DEFAULT FALSE,
  -- 商品库删除了该规格：不再出现在商家库存列表，也不再调整或发布预警；行保留给未结预占与流水。
  ADD COLUMN retired BOOLEAN NOT NULL DEFAULT FALSE,
  ADD KEY idx_shop (shop_id, sku_id);
-- 上线时已处于预警的规格视为已提醒，避免首次变动集中补发。
UPDATE sku_stock SET low_alerted = available <= alert_threshold;

-- 商品编辑带出的调整以 "edit:" + 幂等键为业务号，放宽到 80。
ALTER TABLE stock_ledger
  MODIFY COLUMN biz_no VARCHAR(80) NOT NULL,
  ADD COLUMN operator VARCHAR(64) NOT NULL DEFAULT '系统',
  ADD COLUMN reason VARCHAR(128) NOT NULL DEFAULT '',
  ADD KEY idx_sku_id (sku_id, id);
