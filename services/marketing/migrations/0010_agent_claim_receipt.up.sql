-- 领取整批券与提交回执同事务，pending 仅存在于尚未提交的事务内。
CREATE TABLE marketing_agent_claim_receipt (
  user_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  request_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('pending','executed','stale') NOT NULL,
  coupon_ids JSON NULL,
  PRIMARY KEY (user_id, proposal_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
