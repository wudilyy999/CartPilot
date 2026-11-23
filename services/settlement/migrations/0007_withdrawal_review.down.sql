-- 仅可在未发生审核时使用。审核发生后保留字段和数据，不能靠回滚结构撤销账务。
ALTER TABLE withdrawal
  DROP KEY idx_status_id,
  DROP KEY uk_review_request,
  DROP COLUMN reject_reason,
  DROP COLUMN reviewed_at,
  DROP COLUMN reviewer_id,
  DROP COLUMN review_request_id,
  MODIFY status VARCHAR(16) NOT NULL COMMENT 'frozen / paid';
