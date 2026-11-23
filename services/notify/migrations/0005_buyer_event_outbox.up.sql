CREATE TABLE buyer_event_outbox (
  id BIGINT PRIMARY KEY,
  buyer_id BIGINT NOT NULL,
  event_type VARCHAR(24) NOT NULL
) ENGINE=InnoDB;
