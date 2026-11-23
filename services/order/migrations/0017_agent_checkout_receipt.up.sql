CREATE TABLE order_agent_checkout_receipt (
  buyer_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  request_key CHAR(47) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('processing', 'stale') NOT NULL,
  message VARCHAR(255) NOT NULL DEFAULT '',
  PRIMARY KEY (buyer_id, proposal_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
