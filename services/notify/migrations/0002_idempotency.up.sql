-- 历史消息没有调用方幂等键，保留 NULL，不伪造可重放的请求身份。
ALTER TABLE message
  ADD COLUMN idempotency_key VARCHAR(128) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin NULL,
  ADD COLUMN fingerprint BINARY(32) NULL,
  ADD UNIQUE KEY uk_recipient_idempotency (user_type, user_id, idempotency_key),
  ADD KEY idx_user_id (user_type, user_id, id),
  ADD CONSTRAINT message_idempotency_pair CHECK ((idempotency_key IS NULL AND fingerprint IS NULL) OR (idempotency_key IS NOT NULL AND fingerprint IS NOT NULL));
