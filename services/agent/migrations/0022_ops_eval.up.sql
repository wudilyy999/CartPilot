CREATE TABLE ops_eval_suite (
 id BIGINT PRIMARY KEY, name VARCHAR(40) NOT NULL, role VARCHAR(16) NOT NULL,
 request_id CHAR(36) NOT NULL UNIQUE
);
CREATE TABLE ops_run_label (
 run_id BIGINT NOT NULL, label VARCHAR(40) NOT NULL, PRIMARY KEY(run_id,label),
 KEY idx_label(label,run_id)
);
CREATE TABLE ops_eval_case (
 id BIGINT AUTO_INCREMENT PRIMARY KEY, suite_id BIGINT NOT NULL, run_id BIGINT NOT NULL,
 label VARCHAR(200) NOT NULL, note VARCHAR(300) NOT NULL,
 created_by BIGINT NOT NULL, created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 prompt VARCHAR(1000) NULL, expected VARCHAR(300) NULL, UNIQUE KEY uk_candidate(suite_id,run_id)
);
CREATE TABLE ops_eval_run (
 id BIGINT PRIMARY KEY,suite_id BIGINT NOT NULL,scene VARCHAR(64) NOT NULL,max_tokens INT NOT NULL,
 request_id CHAR(36) NOT NULL UNIQUE,actor_id BIGINT NOT NULL,
 started_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),finished_at DATETIME(3) NULL,
 active_slot TINYINT NULL,UNIQUE KEY uk_active(suite_id,active_slot)
);
CREATE TABLE ops_eval_result (
 eval_id BIGINT NOT NULL,case_id BIGINT NOT NULL,title VARCHAR(200) NOT NULL,
 prompt VARCHAR(1000) NOT NULL,expected VARCHAR(300) NOT NULL,status VARCHAR(16) NOT NULL,
 started_at DATETIME(3) NULL,duration_ms BIGINT NULL,tokens BIGINT NULL,failure VARCHAR(120) NULL,
 PRIMARY KEY(eval_id,case_id),KEY idx_work(status,eval_id,case_id)
);
