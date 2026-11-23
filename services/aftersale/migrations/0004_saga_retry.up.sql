-- 退款 Saga 续跑退避（docs/platform/08 §5.2）：attempts 为连续失败次数（有步骤完成即清零），next_retry_at 为下一次自动续跑时间
-- （done / failed 为 NULL），last_error 为最近一次失败原因，current_step 为下一个待执行（或失败）的步骤；
-- 失败次数达到上限置 status='failed'，不再自动续跑，转人工处理。定时任务按 (status, next_retry_at) 取到期的 Saga。
ALTER TABLE refund_saga
  MODIFY status VARCHAR(16) NOT NULL COMMENT 'running/done/failed（failed：重试达到上限，转人工）',
  ADD COLUMN attempts INT NOT NULL DEFAULT 0 AFTER current_step,
  ADD COLUMN next_retry_at DATETIME(3) NULL AFTER attempts,
  ADD COLUMN last_error VARCHAR(512) NOT NULL DEFAULT '' AFTER next_retry_at,
  ADD KEY idx_status_retry (status, next_retry_at);
-- 迁移前已在进行中的 Saga 立即到期，由下一次扫描续跑。
UPDATE refund_saga SET next_retry_at=updated_at WHERE status='running';
