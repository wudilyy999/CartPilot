CREATE TABLE agent_memory (
 id BIGINT PRIMARY KEY, owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL, content VARCHAR(400) NOT NULL,
 source_conversation_id BIGINT NOT NULL, source_message_id BIGINT NOT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), deleted_at DATETIME(3) NULL,
 INDEX idx_owner(owner_key,deleted_at,id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
CREATE TABLE agent_feedback (
 owner_key VARCHAR(100) COLLATE utf8mb4_bin NOT NULL, message_id BIGINT NOT NULL, run_id BIGINT NOT NULL,
 rating VARCHAR(10) NOT NULL, reason VARCHAR(800) NOT NULL DEFAULT '',
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3), updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 PRIMARY KEY(owner_key,message_id), INDEX idx_rating_time(rating,updated_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
