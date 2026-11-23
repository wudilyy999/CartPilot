-- 日志保留边界与世代。旧搜索游标越过保留范围或遇到恢复世代时必须重建。
ALTER TABLE search_change_lock
  ADD COLUMN epoch CHAR(36) NOT NULL DEFAULT '',
  ADD COLUMN floor_seq BIGINT NOT NULL DEFAULT 0;
UPDATE search_change_lock SET epoch=UUID() WHERE id=1;
