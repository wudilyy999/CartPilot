CREATE TABLE aftersale_agent_receipt (
  buyer_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('executed','stale') NOT NULL,
  as_no VARCHAR(32) NOT NULL DEFAULT '',
  PRIMARY KEY (buyer_id,proposal_id)
) ENGINE=InnoDB;
