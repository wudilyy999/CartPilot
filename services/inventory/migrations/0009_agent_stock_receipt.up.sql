-- pending 仅存在于未提交事务中，库存、流水、事件与执行回执同事务提交。
CREATE TABLE inventory_agent_stock_receipt (
  shop_id BIGINT NOT NULL,
  staff_id BIGINT NOT NULL,
  proposal_id BIGINT NOT NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  request_digest CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('pending','executed','stale','failed') NOT NULL,
  PRIMARY KEY (shop_id, staff_id, proposal_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
