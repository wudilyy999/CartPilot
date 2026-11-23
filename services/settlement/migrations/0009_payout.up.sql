ALTER TABLE withdrawal
  ADD COLUMN payout_txn_no VARCHAR(64) NULL,
  ADD COLUMN payout_finished_at DATETIME(3) NULL,
  ADD UNIQUE KEY uk_payout_txn (payout_txn_no);
