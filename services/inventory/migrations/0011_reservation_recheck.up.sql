-- 单独记录下次核对时刻，始终保留订单最初的预占截止时间。
ALTER TABLE stock_reservation
  ADD COLUMN retry_at DATETIME(3) NULL,
  ADD COLUMN next_scan_at DATETIME(3) GENERATED ALWAYS AS
    (COALESCE(retry_at, TIMESTAMPADD(MINUTE,5,expires_at))) VIRTUAL,
  ADD INDEX idx_reservation_scan (status, next_scan_at);
