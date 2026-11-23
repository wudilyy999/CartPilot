-- 仅可在没有新评价受理时回退结构。
ALTER TABLE review
  DROP INDEX uk_review_order_item,
  DROP INDEX uk_review_buyer_key,
  DROP INDEX idx_review_queue,
  DROP COLUMN order_item_id,
  DROP COLUMN submission_key,
  DROP COLUMN reviewer_id,
  DROP COLUMN decision_request_id,
  DROP COLUMN decision_reason,
  DROP COLUMN reviewed_at,
  ALTER COLUMN status SET DEFAULT 'visible';
