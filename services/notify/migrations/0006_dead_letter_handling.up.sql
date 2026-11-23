ALTER TABLE mq_dead_letter
  ADD COLUMN record_id BIGINT NOT NULL AUTO_INCREMENT UNIQUE,
  ADD COLUMN status ENUM('open','replayed','discarded') NOT NULL DEFAULT 'open',
  ADD COLUMN attempts INT NULL,
  ADD COLUMN handled_by BIGINT NULL,
  ADD COLUMN handled_at DATETIME(3) NULL,
  ADD COLUMN handle_reason VARCHAR(500) NOT NULL DEFAULT '',
  ADD COLUMN handle_request VARCHAR(64) NOT NULL DEFAULT '',
  ADD KEY idx_group_status (consumer_group,status,topic);
