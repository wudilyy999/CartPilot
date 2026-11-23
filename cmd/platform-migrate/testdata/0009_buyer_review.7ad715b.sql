-- 历史记录没有订单行或可核对的审核凭据，保留原文但不继续公开。
ALTER TABLE review
  ADD COLUMN order_item_id BIGINT NULL,
  ADD COLUMN submission_key VARBINARY(64) NULL,
  ADD COLUMN reviewer_id BIGINT NULL,
  ADD COLUMN decision_request_id VARCHAR(64) NULL,
  ADD COLUMN decision_reason VARCHAR(500) NOT NULL DEFAULT '',
  ADD COLUMN reviewed_at DATETIME(3) NULL,
  ALTER COLUMN status SET DEFAULT 'pending',
  ADD UNIQUE KEY uk_review_order_item (order_item_id),
  ADD UNIQUE KEY uk_review_buyer_key (buyer_id, submission_key),
  ADD KEY idx_review_queue (status, id);

UPDATE review SET status='legacy_hidden' WHERE status='visible';
