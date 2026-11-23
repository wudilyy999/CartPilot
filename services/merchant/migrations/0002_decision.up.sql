-- 审核决定落库：佣金方案与经营类目，建店时落到 shop / shop_category。
ALTER TABLE merchant_application
  ADD COLUMN commission_plan_id BIGINT NOT NULL DEFAULT 0 AFTER reject_reason,
  ADD COLUMN category_ids JSON NULL AFTER commission_plan_id;

