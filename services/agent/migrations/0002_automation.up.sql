ALTER TABLE agent_run ADD COLUMN run_trigger VARCHAR(20) NOT NULL DEFAULT 'user';
CREATE TABLE agent_automation (
 id BIGINT PRIMARY KEY, owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL, principal JSON NOT NULL,
 kind VARCHAR(30) NOT NULL, title VARCHAR(100) NOT NULL, rule_label VARCHAR(200) NOT NULL, rule_json JSON NOT NULL,
 target_label VARCHAR(200) NULL, target_image VARCHAR(500) NULL,
 status VARCHAR(20) NOT NULL DEFAULT 'active', trigger_count BIGINT NOT NULL DEFAULT 0, max_triggers BIGINT NULL,
 last_triggered_at DATETIME(3) NULL, conversation_id BIGINT NULL, source_proposal_id BIGINT NULL,
 request_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_owner_request(owner_key,request_key), UNIQUE KEY uk_proposal(source_proposal_id),
 INDEX idx_owner(owner_key,id), INDEX idx_kind_status(kind,status,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE automation_watch (
 key_type VARCHAR(20) NOT NULL, key_id VARCHAR(64) COLLATE utf8mb4_bin NOT NULL, automation_id BIGINT NOT NULL,
 PRIMARY KEY(key_type,key_id,automation_id), INDEX idx_automation(automation_id)
) ENGINE=InnoDB;
CREATE TABLE automation_trigger (
 automation_id BIGINT NOT NULL, event_id VARCHAR(100) COLLATE utf8mb4_bin NOT NULL, owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
 subject VARCHAR(100) NOT NULL, outcome VARCHAR(10) NOT NULL, result VARCHAR(300) NOT NULL, notice JSON NULL, notified BOOLEAN NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(automation_id,event_id), INDEX idx_subject(automation_id,outcome,created_at,subject), INDEX idx_owner(owner_key,outcome,created_at),
 INDEX idx_pending(notified,created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE automation_check (
 automation_id BIGINT NOT NULL, event_id VARCHAR(100) COLLATE utf8mb4_bin NOT NULL, event_type VARCHAR(60) NOT NULL, facts JSON NOT NULL,
 attempts INT NOT NULL DEFAULT 0, next_at DATETIME(3) NOT NULL, last_error VARCHAR(300) NOT NULL DEFAULT '',
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(automation_id,event_id), INDEX idx_due(next_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE mq_dead_letter (
 consumer_group VARCHAR(64) NOT NULL, message_id VARCHAR(64) NOT NULL, message_key VARCHAR(64) NOT NULL,
 topic VARCHAR(64) NOT NULL, tag VARCHAR(64) NOT NULL, payload LONGBLOB NOT NULL, cause TEXT NOT NULL, created_at DATETIME(3) NOT NULL,
 PRIMARY KEY (consumer_group, message_id), KEY idx_created (created_at)
);
