-- 批次及明细是资金归属和审核凭据。本迁移禁止降级，避免隐式提交的 DDL 删除凭据。
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'settlement migration 0008 is irreversible; preserve review and settlement evidence';
