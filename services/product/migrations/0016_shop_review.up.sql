ALTER TABLE review
  ADD COLUMN reply_request VARBINARY(64) NULL,
  ADD COLUMN appeal_request VARBINARY(64) NULL,
  ADD COLUMN appeal_reason VARCHAR(300) NOT NULL DEFAULT '',
  ADD COLUMN appeal_status VARCHAR(16) NULL,
  ADD COLUMN appeal_decision_request VARBINARY(64) NULL,
  ADD COLUMN appeal_reviewer BIGINT NULL,
  ADD COLUMN appeal_decision_reason VARCHAR(500) NOT NULL DEFAULT '',
  ADD UNIQUE KEY uk_reply_request (reply_request),
  ADD UNIQUE KEY uk_appeal_request (appeal_request),
  ADD UNIQUE KEY uk_appeal_decision (appeal_decision_request),
  ADD KEY idx_appeal_queue (appeal_status,id);
