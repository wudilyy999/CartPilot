-- 保留消费凭据，应用回退不需要回退表结构。
SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'order migration 0015 preserves review projection receipts';
