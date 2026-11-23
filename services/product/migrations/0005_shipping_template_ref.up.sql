-- 运费模板引用登记（docs/platform/05 M-SHOP-04、09 §3）：模板本体在 merchant 库，product 记下模板归属店铺与是否已删除（退役）。
-- 保存商品对这一行加共享锁，RetireShippingTemplate 加排他锁后统计引用：被商品引用的模板不能删除、已删除的模板不能再被引用，并发下同样成立。
CREATE TABLE shipping_template_ref (
  id BIGINT PRIMARY KEY,            -- merchant shipping_template.id
  shop_id BIGINT NOT NULL,          -- 首次被商品引用或退役时登记的归属店铺
  retired_at DATETIME(3) NULL       -- 非 NULL 表示模板已删除，商品不能再引用
);

-- 回填已有引用：发布前须确认没有模板被多个店铺的商品引用（见改动记录的启用说明），否则这里只取其中一家。
INSERT INTO shipping_template_ref (id, shop_id)
SELECT shipping_template_id, MIN(shop_id) FROM spu WHERE shipping_template_id > 0 GROUP BY shipping_template_id;

ALTER TABLE spu ADD KEY idx_shipping_template (shipping_template_id);
