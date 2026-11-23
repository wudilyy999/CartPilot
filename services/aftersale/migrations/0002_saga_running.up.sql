-- running 是步骤已领取但结果未持久化的 intent；租约过期后由 Resume 用相同参数重放。
ALTER TABLE refund_saga_step MODIFY status VARCHAR(16) NOT NULL COMMENT 'pending/running/done/failed',
  ADD COLUMN lease_until DATETIME(3) NULL;
