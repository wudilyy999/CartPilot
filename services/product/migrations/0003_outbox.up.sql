-- product 服务的本地消息表、消费去重与死信（docs/platform/08 §1.1、10 §1 vc_product）。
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

CREATE TABLE mq_dead_letter (
  consumer_group VARCHAR(64) NOT NULL,
  message_id VARCHAR(64) NOT NULL,
  message_key VARCHAR(64) NOT NULL,
  topic VARCHAR(64) NOT NULL,
  tag VARCHAR(64) NOT NULL,
  payload LONGBLOB NOT NULL,
  cause TEXT NOT NULL,
  created_at DATETIME(3) NOT NULL,
  PRIMARY KEY (consumer_group, message_id),
  KEY idx_created (created_at),
  KEY idx_key (message_key)
);
