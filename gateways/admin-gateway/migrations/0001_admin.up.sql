CREATE TABLE admin_role (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  name VARCHAR(80) NOT NULL UNIQUE,
  description VARCHAR(255) NOT NULL,
  permissions JSON NOT NULL
);

CREATE TABLE admin_staff (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  username VARCHAR(64) CHARACTER SET ascii COLLATE ascii_bin NOT NULL UNIQUE,
  name VARCHAR(80) NOT NULL,
  title VARCHAR(80) NOT NULL,
  status ENUM('pending', 'active', 'disabled') NOT NULL,
  root_marker TINYINT NULL UNIQUE,
  password_hash VARCHAR(255) NULL,
  totp_seed VARBINARY(128) NULL,
  last_totp BIGINT NOT NULL DEFAULT -1,
  failures INT NOT NULL DEFAULT 0,
  locked_until DATETIME(3) NULL,
  last_login_at DATETIME(3) NULL
);

CREATE TABLE admin_staff_role (
  staff_id BIGINT NOT NULL,
  role_id BIGINT NOT NULL,
  PRIMARY KEY (staff_id, role_id),
  KEY (role_id, staff_id),
  FOREIGN KEY (staff_id) REFERENCES admin_staff(id),
  FOREIGN KEY (role_id) REFERENCES admin_role(id)
);

CREATE TABLE admin_session (
  id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin PRIMARY KEY,
  staff_id BIGINT NOT NULL,
  expires_at DATETIME(3) NOT NULL,
  revoked BOOL NOT NULL DEFAULT FALSE,
  KEY (staff_id),
  KEY (expires_at),
  FOREIGN KEY (staff_id) REFERENCES admin_staff(id)
);

CREATE TABLE admin_refresh_token (
  digest BINARY(32) PRIMARY KEY,
  session_id CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
  consumed BOOL NOT NULL DEFAULT FALSE,
  FOREIGN KEY (session_id) REFERENCES admin_session(id) ON DELETE CASCADE
);

CREATE TABLE admin_login_rate (
  ip VARCHAR(45) CHARACTER SET ascii PRIMARY KEY,
  bucket BIGINT NOT NULL,
  attempts INT NOT NULL
);

CREATE TABLE admin_audit_log (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  actor_id BIGINT NOT NULL,
  actor VARCHAR(80) NOT NULL,
  permission VARCHAR(80) NOT NULL,
  target VARCHAR(255) NOT NULL,
  summary VARCHAR(255) NOT NULL,
  ip VARCHAR(45) NOT NULL,
  request_id CHAR(36) NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  result ENUM('pending', 'succeeded', 'failed', 'unknown') NOT NULL,
  code VARCHAR(80) NOT NULL DEFAULT '',
  target_refs JSON NULL,
  reason VARCHAR(512) NOT NULL DEFAULT '',
  idem_key CHAR(36) CHARACTER SET ascii COLLATE ascii_bin NULL,
  fingerprint CHAR(64) CHARACTER SET ascii COLLATE ascii_bin NULL,
  http_status SMALLINT NULL,
  response JSON NULL,
  UNIQUE (actor_id, idem_key),
  KEY (created_at, id)
);

CREATE TABLE admin_campaign_label (
  kind ENUM('coupon', 'flash') NOT NULL,
  domain_id BIGINT NOT NULL,
  title VARCHAR(80) NOT NULL,
  PRIMARY KEY (kind, domain_id)
);

CREATE TABLE admin_todo (
  id BIGINT NOT NULL AUTO_INCREMENT PRIMARY KEY,
  title VARCHAR(160) NOT NULL,
  description VARCHAR(500) NOT NULL,
  status ENUM('open', 'done') NOT NULL DEFAULT 'open',
  created_by BIGINT NOT NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  completed_by BIGINT NULL,
  completed_at DATETIME(3) NULL,
  KEY (status, id),
  FOREIGN KEY (created_by) REFERENCES admin_staff(id),
  FOREIGN KEY (completed_by) REFERENCES admin_staff(id)
);
