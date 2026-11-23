-- 升级时暂停售后写者。旧 returned 截止时间来自填写运单，不能当作签收事实。
ALTER TABLE aftersale MODIFY deadline_at DATETIME(3) NULL;
UPDATE aftersale SET deadline_at=NULL WHERE status='returned';
CREATE TABLE return_delivery (
  as_no VARCHAR(32) PRIMARY KEY,
  carrier VARCHAR(32) COLLATE utf8mb4_bin NOT NULL,
  waybill_no VARCHAR(20) COLLATE utf8mb4_bin NOT NULL,
  delivered_at DATETIME(3) NULL,
  UNIQUE KEY uk_waybill (carrier, waybill_no)
);
