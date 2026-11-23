DROP TABLE outbox;
ALTER TABLE aftersale_log DROP COLUMN action, MODIFY reason VARCHAR(500) NOT NULL DEFAULT '';
ALTER TABLE aftersale DROP KEY idx_status_deadline, DROP COLUMN return_waybill_no, DROP COLUMN return_carrier,
  DROP COLUMN return_address, DROP COLUMN description, DROP COLUMN line_snapshot, DROP COLUMN shop_name, DROP COLUMN trade_no;
