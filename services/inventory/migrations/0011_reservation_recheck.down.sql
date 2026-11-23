ALTER TABLE stock_reservation DROP INDEX idx_reservation_scan, DROP COLUMN next_scan_at, DROP COLUMN retry_at;
