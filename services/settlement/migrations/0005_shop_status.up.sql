-- 店铺冻结状态（docs/platform/06 A-MER-04）：由 merchant.frozen / unfrozen 事件维护，冻结期间拒绝提现。
-- vc_merchant 是按 shop_id 分区的顺序主题，cg_settlement 顺序消费，同一店铺的冻结与解冻按发生顺序应用。没有行表示未冻结。
CREATE TABLE shop_status (
  shop_id BIGINT PRIMARY KEY,
  status VARCHAR(16) NOT NULL,        -- frozen / active
  updated_at DATETIME(3) NOT NULL
);
