ALTER TABLE review DROP INDEX idx_appeal_queue, DROP INDEX uk_appeal_decision, DROP INDEX uk_appeal_request, DROP INDEX uk_reply_request,
  DROP COLUMN appeal_decision_reason, DROP COLUMN appeal_reviewer, DROP COLUMN appeal_decision_request,
  DROP COLUMN appeal_status, DROP COLUMN appeal_reason, DROP COLUMN appeal_request, DROP COLUMN reply_request;
