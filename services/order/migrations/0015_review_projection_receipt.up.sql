-- 投影、消息去重和内容凭据同事务提交。旧去重记录没有可核实的内容，不回填。
CREATE TABLE review_projection_receipt (
  event_id VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  content_fingerprint BINARY(32) NOT NULL
);
