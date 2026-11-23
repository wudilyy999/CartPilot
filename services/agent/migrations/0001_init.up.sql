CREATE TABLE agent_owner_guard (owner_key VARCHAR(100) COLLATE utf8mb4_bin PRIMARY KEY) ENGINE=InnoDB;
CREATE TABLE agent_conversation (
 id BIGINT PRIMARY KEY, owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
 title VARCHAR(200) NOT NULL, preview TEXT NOT NULL, next_seq BIGINT NOT NULL DEFAULT 0,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 INDEX idx_owner_time(owner_key,updated_at,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_message (
 id BIGINT PRIMARY KEY, conversation_id BIGINT NOT NULL, seq BIGINT NOT NULL, role VARCHAR(20) NOT NULL,
 content MEDIUMTEXT NOT NULL, run_id BIGINT NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_conv_seq(conversation_id,seq), INDEX idx_run(run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_run (
 id BIGINT PRIMARY KEY,conversation_id BIGINT NOT NULL,owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,
 principal JSON NOT NULL,page_context JSON NOT NULL,request_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,fingerprint CHAR(64) NOT NULL,
 message_id BIGINT NOT NULL,user_message_id BIGINT NOT NULL,status VARCHAR(32) NOT NULL,active_slot TINYINT NULL,
 owner_worker VARCHAR(100) NOT NULL DEFAULT '',fence BIGINT NOT NULL DEFAULT 0,lease_until DATETIME(3) NULL,
 cancel_requested BOOLEAN NOT NULL DEFAULT FALSE,event_seq BIGINT NOT NULL DEFAULT 0,
 run_usage JSON NULL,error_code VARCHAR(100) NOT NULL DEFAULT '',
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 UNIQUE KEY uk_conv_active(conversation_id,active_slot), UNIQUE KEY uk_owner_request(owner_key,request_key),
 INDEX idx_status_lease(status,lease_until),INDEX idx_owner_status(owner_key,status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_run_outbox (
 run_id BIGINT PRIMARY KEY,delivered BOOLEAN NOT NULL DEFAULT FALSE,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),INDEX idx_delivery(delivered,run_id)
) ENGINE=InnoDB;
CREATE TABLE agent_run_event (
 run_id BIGINT NOT NULL,seq BIGINT NOT NULL,type VARCHAR(60) NOT NULL,payload JSON NOT NULL,
 delivered BOOLEAN NOT NULL DEFAULT FALSE,created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(run_id,seq),INDEX idx_delivery(delivered,run_id,seq)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_tool_call (
 run_id BIGINT NOT NULL,seq BIGINT NOT NULL,tool VARCHAR(100) NOT NULL,args JSON NOT NULL,result JSON NOT NULL,
 status VARCHAR(20) NOT NULL,latency_ms BIGINT NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),PRIMARY KEY(run_id,seq)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_proposal (
 id BIGINT PRIMARY KEY,owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL,conversation_id BIGINT NOT NULL,run_id BIGINT NOT NULL,
 kind VARCHAR(40) NOT NULL,required_scope VARCHAR(80) NOT NULL,payload JSON NOT NULL,snapshot JSON NOT NULL,fingerprint CHAR(64) NOT NULL,
 title VARCHAR(200) NOT NULL,preview_lines JSON NOT NULL,effect TEXT NOT NULL,rationale TEXT NOT NULL,
 status VARCHAR(20) NOT NULL DEFAULT 'pending',version BIGINT NOT NULL DEFAULT 1,decided_version BIGINT NOT NULL DEFAULT 0,decision VARCHAR(10) NOT NULL DEFAULT '',
 expires_at DATETIME(3) NOT NULL,decided_at DATETIME(3) NULL,executed_at DATETIME(3) NULL,result JSON NULL,diff JSON NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 INDEX idx_owner_status(owner_key,status),INDEX idx_expires(status,expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
