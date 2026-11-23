-- 修改稿处理后删除 spu_draft，保留上次决定的时间以避免后续稿件复用旧的审核凭据。
ALTER TABLE spu ADD COLUMN last_reviewed_revision_at DATETIME(3) NULL;
