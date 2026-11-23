ALTER TABLE withdrawal
  MODIFY status VARCHAR(16) NOT NULL COMMENT 'frozen / approved / rejected / paid',
  ADD COLUMN review_request_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  ADD COLUMN reviewer_id BIGINT NULL,
  ADD COLUMN reviewed_at DATETIME(3) NULL,
  ADD COLUMN reject_reason VARCHAR(512) NOT NULL DEFAULT '',
  ADD UNIQUE KEY uk_review_request (review_request_id),
  ADD KEY idx_status_id (status, id);
