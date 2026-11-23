UPDATE aftersale SET deadline_at=DATE_ADD(updated_at,INTERVAL 7 DAY) WHERE deadline_at IS NULL;
ALTER TABLE aftersale MODIFY deadline_at DATETIME(3) NOT NULL;
DROP TABLE return_delivery;
