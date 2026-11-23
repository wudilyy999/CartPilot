-- biz_no 保持 VARCHAR(80)，不缩回 32：0006 之后的业务号可能是 36 字符的 UUID 幂等键或 "edit:" + 幂等键，
-- 缩短会因数据过长失败、迁移停在脏状态；放宽的长度对 0005 及更早的代码无影响。
ALTER TABLE stock_ledger DROP KEY idx_sku_id, DROP COLUMN reason, DROP COLUMN operator;
ALTER TABLE sku_stock DROP KEY idx_shop, DROP COLUMN retired, DROP COLUMN low_alerted, DROP COLUMN alert_threshold;
