-- 只读一致快照。结果列出差异；处理中有通道流水表示待收回执，历史已打款无通道流水需人工核对。
WITH postings AS (
  SELECT j.*, d.owner_id AS debit_shop, d.type AS debit_type, d.owner_type AS debit_owner,
         c.owner_id AS credit_owner_id, c.type AS credit_type, c.owner_type AS credit_owner
  FROM settlement_db.journal_entry j
  LEFT JOIN settlement_db.account d ON d.id=j.debit_account
  LEFT JOIN settlement_db.account c ON c.id=j.credit_account
  WHERE j.biz_type IN ('payout','payout_return')
), affected_accounts AS (
  SELECT * FROM settlement_db.account WHERE
     (owner_type='merchant' AND type IN ('merchant_frozen','merchant_available')) OR
     (owner_type='platform' AND type='payout_clearing')
)
SELECT 'channel_or_receipt_mismatch' AS issue, CAST(w.id AS CHAR) AS reference_id
FROM settlement_db.withdrawal w LEFT JOIN paymock_db.payout p ON p.withdrawal_id=w.id
WHERE (w.status IN ('paid','failed') OR p.withdrawal_id IS NOT NULL)
  AND NOT (p.withdrawal_id IS NOT NULL AND w.status=p.status AND w.shop_id=p.shop_id
    AND w.amount_cents=p.amount_cents AND w.review_request_id <=> p.review_request_id
    AND w.payout_txn_no <=> CONCAT('mock-payout-',w.id) AND w.payout_finished_at <=> p.finished_at)
UNION ALL
SELECT 'orphan_channel', CAST(p.withdrawal_id AS CHAR) FROM paymock_db.payout p
LEFT JOIN settlement_db.withdrawal w ON w.id=p.withdrawal_id WHERE w.id IS NULL
UNION ALL
SELECT 'freeze_posting_mismatch', CAST(w.id AS CHAR) FROM settlement_db.withdrawal w
WHERE NOT EXISTS (
  SELECT 1 FROM settlement_db.journal_entry j
  JOIN settlement_db.account d ON d.id=j.debit_account
  JOIN settlement_db.account c ON c.id=j.credit_account
  WHERE j.biz_type='withdrawal' AND j.biz_no=w.idempotency_key AND j.entry_seq=0 AND j.amount_cents=w.amount_cents
    AND d.owner_type='merchant' AND d.owner_id=w.shop_id AND d.type='merchant_available'
    AND c.owner_type='merchant' AND c.owner_id=w.shop_id AND c.type='merchant_frozen')
UNION ALL
SELECT 'unexpected_freeze_posting', j.biz_no FROM settlement_db.journal_entry j
WHERE j.biz_type='withdrawal' AND (j.entry_seq<>0 OR NOT EXISTS (
  SELECT 1 FROM settlement_db.withdrawal w WHERE w.idempotency_key=j.biz_no))
UNION ALL
SELECT 'missing_posting', CAST(w.id AS CHAR) FROM settlement_db.withdrawal w
WHERE w.status IN ('paid','failed') AND NOT EXISTS (
  SELECT 1 FROM postings j WHERE j.biz_no=CAST(w.id AS CHAR)
    AND j.biz_type=IF(w.status='paid','payout','payout_return') AND j.entry_seq=0)
UNION ALL
SELECT 'unexpected_posting', j.biz_no FROM postings j
LEFT JOIN settlement_db.withdrawal w ON j.biz_no=CAST(w.id AS CHAR)
WHERE NOT COALESCE(j.entry_seq=0 AND w.amount_cents=j.amount_cents AND j.debit_owner='merchant'
  AND j.debit_type='merchant_frozen' AND j.debit_shop=w.shop_id AND (
    (w.status='paid' AND j.biz_type='payout' AND j.credit_owner='platform' AND j.credit_owner_id=0 AND j.credit_type='payout_clearing')
    OR (w.status='failed' AND j.biz_type='payout_return' AND j.credit_owner='merchant' AND j.credit_owner_id=w.shop_id AND j.credit_type='merchant_available')
  ),FALSE)
UNION ALL
SELECT 'account_balance_mismatch', CAST(a.id AS CHAR) FROM affected_accounts a
WHERE a.balance_cents <> COALESCE((SELECT SUM(amount_cents) FROM settlement_db.journal_entry WHERE credit_account=a.id),0)
                       - COALESCE((SELECT SUM(amount_cents) FROM settlement_db.journal_entry WHERE debit_account=a.id),0);
