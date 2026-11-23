-- 结算在同实例的 InnoDB 事务中锁定店铺单范围，覆盖已有售后和首张售后的插入。
ALTER TABLE aftersale ADD KEY idx_settlement_order (order_no, status);
