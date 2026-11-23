-- 批次写入停用后才可降迁；缺少指定索引时批次检查失败。
ALTER TABLE aftersale DROP KEY idx_settlement_order;
