CREATE TABLE license_image (
  object_key CHAR(36) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  staff_id BIGINT NOT NULL,
  content_type VARCHAR(32) NOT NULL,
  content MEDIUMBLOB NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  KEY idx_owner_created (staff_id, created_at)
);
