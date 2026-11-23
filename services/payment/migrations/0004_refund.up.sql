-- 退款单（docs/platform/08 §5、09 §8）：refund_no 由售后单号确定性派生，主键保证同一退款只执行一次。
CREATE TABLE refund (
  refund_no VARCHAR(40) PRIMARY KEY,
  payment_no VARCHAR(32) NOT NULL,
  trade_no VARCHAR(32) NOT NULL,
  aftersale_no VARCHAR(32) NOT NULL,
  amount_cents BIGINT NOT NULL,
  status VARCHAR(16) NOT NULL,          -- succeeded（模拟通道同步成功）
  channel_refund_no VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_payment (payment_no)
);
