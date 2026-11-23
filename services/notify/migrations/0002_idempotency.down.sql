ALTER TABLE message
  DROP CHECK message_idempotency_pair,
  DROP INDEX uk_recipient_idempotency,
  DROP INDEX idx_user_id,
  DROP COLUMN idempotency_key,
  DROP COLUMN fingerprint;
