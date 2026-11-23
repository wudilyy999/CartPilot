ALTER TABLE payment DROP KEY idx_payment_bill, DROP KEY idx_payment_poll, DROP COLUMN next_query_at;
ALTER TABLE payment_anomaly DROP KEY uk_anomaly_fingerprint, DROP COLUMN fingerprint;
