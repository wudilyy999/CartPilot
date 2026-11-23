-- 商家商品管理（docs/platform/05 §3、09 §3）：类目属性模板、驳回原因、运费模板引用、店铺商品列表索引、待审版本与价格变更日志。
ALTER TABLE category ADD COLUMN attribute_template JSON NULL AFTER commission_rate_bp; -- [{name,input_type,options,required}]，NULL 表示不限制

ALTER TABLE spu
  ADD COLUMN reject_reason VARCHAR(256) NOT NULL DEFAULT '' AFTER status,
  ADD COLUMN shipping_template_id BIGINT NOT NULL DEFAULT 0 AFTER reject_reason,
  DROP KEY idx_shop,
  ADD KEY idx_shop_status_updated (shop_id, status, updated_at);

-- 在售商品修改标题、类目或图片后的待审版本，审核通过后覆盖线上版本。
CREATE TABLE spu_draft (
  spu_id BIGINT PRIMARY KEY,
  title VARCHAR(200) NOT NULL,
  category_id BIGINT NOT NULL,
  images JSON NOT NULL,
  submitted_at DATETIME(3) NOT NULL
);

CREATE TABLE price_change_log (
  id BIGINT PRIMARY KEY,
  sku_id BIGINT NOT NULL,
  spu_id BIGINT NOT NULL,
  old_cents INT NOT NULL,
  new_cents INT NOT NULL,
  actor VARCHAR(64) NOT NULL,
  created_at DATETIME(3) NOT NULL,
  KEY idx_sku_time (sku_id, created_at)
);
