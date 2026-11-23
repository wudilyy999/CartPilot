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
  KEY idx_created (created_at)
);
