-- 历史异常保留原样。新增指纹使同一异常可安全重放。
ALTER TABLE payment_anomaly
  ADD COLUMN fingerprint BINARY(32) NULL,
  ADD UNIQUE KEY uk_anomaly_fingerprint (fingerprint);
ALTER TABLE payment
  ADD COLUMN next_query_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  ADD KEY idx_payment_poll (status, next_query_at, payment_no),
  ADD KEY idx_payment_bill (status, paid_at);
