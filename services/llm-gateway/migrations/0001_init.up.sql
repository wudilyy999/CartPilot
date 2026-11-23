CREATE TABLE llm_call (
  call_id VARCHAR(100) COLLATE utf8mb4_bin PRIMARY KEY,
  run_id VARCHAR(64) NOT NULL,
  subject VARCHAR(100) NOT NULL,
  model VARCHAR(160) NOT NULL,
  status VARCHAR(32) NOT NULL,
  reserved_tokens BIGINT NOT NULL,
  input_tokens BIGINT NULL,
  output_tokens BIGINT NULL,
  cached_tokens BIGINT NULL,
  total_tokens BIGINT NULL,
  cost_micros BIGINT NULL,
  latency_ms BIGINT NULL,
  created_at DATETIME(3) NOT NULL,
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  INDEX idx_time(created_at), INDEX idx_run(run_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
