-- notify_db：站内信（docs/platform/09 §12）。
CREATE TABLE message (
  id BIGINT PRIMARY KEY,
  user_type VARCHAR(16) NOT NULL,      -- buyer / merchant
  user_id BIGINT NOT NULL,
  type VARCHAR(24) NOT NULL,
  title VARCHAR(200) NOT NULL,
  body VARCHAR(2000) NOT NULL,
  link VARCHAR(500) NOT NULL DEFAULT '',
  read_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_user_type_time (user_type, user_id, type, id),
  KEY idx_unread (user_type, user_id, read_at)
);
