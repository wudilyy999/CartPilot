-- NULL 表示尚未确认实物。历史确认只用于约束剩余可退数量，升级不自动补写库存流水。
ALTER TABLE aftersale ADD COLUMN return_restock BOOLEAN NULL;
UPDATE aftersale a SET return_restock=FALSE WHERE EXISTS (
 SELECT 1 FROM aftersale_log l WHERE l.as_no=a.as_no AND l.from_status='returned' AND l.to_status='refunding'
);
