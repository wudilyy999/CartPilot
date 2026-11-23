CREATE TABLE category_operation (
 request_id CHAR(36) PRIMARY KEY,
 category_id BIGINT NOT NULL,
 actor_id BIGINT NOT NULL,
 rate_bp INT NULL,
 created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
 KEY idx_category_rate(category_id,created_at)
);
