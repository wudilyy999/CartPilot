CREATE TABLE payout (
  withdrawal_id BIGINT PRIMARY KEY,
  shop_id BIGINT NOT NULL,
  amount_cents BIGINT NOT NULL,
  review_request_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  status ENUM('paid','failed') NOT NULL,
  finished_at DATETIME(3) NOT NULL
);
