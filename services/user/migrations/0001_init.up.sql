-- user_db（docs/platform/09 §1）。手机号、地址加密存储，phone_digest 为 HMAC 内容指纹用于唯一与检索。
CREATE TABLE user (
  id BIGINT PRIMARY KEY,
  phone_cipher VARBINARY(128) NOT NULL,
  phone_digest BINARY(32) NOT NULL,
  password_hash VARCHAR(128) NOT NULL DEFAULT '',
  nickname VARCHAR(32) NOT NULL,
  avatar_key VARCHAR(255) NOT NULL DEFAULT '',
  status VARCHAR(16) NOT NULL DEFAULT 'active',
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  UNIQUE KEY uk_phone_digest (phone_digest)
);

CREATE TABLE user_address (
  id BIGINT PRIMARY KEY,
  user_id BIGINT NOT NULL,
  receiver_cipher VARBINARY(256) NOT NULL,
  phone_cipher VARBINARY(128) NOT NULL,
  phone_masked VARCHAR(16) NOT NULL,
  region VARCHAR(64) NOT NULL,
  detail_cipher VARBINARY(512) NOT NULL,
  is_default TINYINT NOT NULL DEFAULT 0,
  deleted_at DATETIME(3) NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL,
  KEY idx_user (user_id, deleted_at)
);

-- 登录日志：生产按月分区（PARTITION BY RANGE COLUMNS(created_at)），由运维任务追加分区；此处为基础结构。
CREATE TABLE login_log (
  id BIGINT PRIMARY KEY,
  user_id BIGINT NOT NULL,
  ip VARCHAR(45) NOT NULL,
  device VARCHAR(64) NOT NULL,
  result VARCHAR(32) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_user_time (user_id, created_at)
);

-- 登录日志与用户事件共用本地消息表（docs/platform/08 §1.1），定义与 pkg/outbox 的规范结构一致。
CREATE TABLE outbox (
  id BIGINT PRIMARY KEY,
  seq BIGINT NOT NULL AUTO_INCREMENT,
  topic VARCHAR(64) NOT NULL,
  tag VARCHAR(64) NOT NULL,
  sharding_key VARCHAR(64) NOT NULL DEFAULT '',
  payload JSON NOT NULL,
  deliver_at DATETIME(3) NULL,
  status TINYINT NOT NULL DEFAULT 0,
  attempts INT NOT NULL DEFAULT 0,
  next_retry_at DATETIME(3) NOT NULL,
  last_error VARCHAR(512) NOT NULL DEFAULT '',
  created_at DATETIME(3) NOT NULL,
  delivered_at DATETIME(3) NULL,
  UNIQUE KEY uk_seq (seq),
  KEY idx_pending (status, seq),
  KEY idx_key_pending (sharding_key, status, seq),
  KEY idx_delivered (status, delivered_at)
);
CREATE TABLE consumed_message (
  consumer_group VARCHAR(64) NOT NULL,
  message_key VARCHAR(64) NOT NULL,
  consumed_at DATETIME(3) NOT NULL,
  PRIMARY KEY (consumer_group, message_key),
  KEY idx_time (consumed_at)
);
