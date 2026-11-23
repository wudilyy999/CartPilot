CREATE TABLE cart_agent_remove_receipt (
  user_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('executed', 'stale') NOT NULL,
  PRIMARY KEY (user_id, proposal_id)
) ENGINE=InnoDB;
