-- 已审核商品的待审版本扩展到品牌、副标题、详情、属性、规格名称与取值（docs/platform/05 M-PROD-03），审核通过后与标题、类目、图片一起生效。
-- 新列允许 NULL：迁移前与滚动发布期间旧代码写入的待审版本只有标题、类目与图片，读取与审核通过时 NULL 沿用线上值，规格不变。
ALTER TABLE spu_draft
  ADD COLUMN brand VARCHAR(64) NULL AFTER images,
  ADD COLUMN subtitle VARCHAR(200) NULL AFTER brand,
  ADD COLUMN description VARCHAR(2048) NULL AFTER subtitle,
  ADD COLUMN attributes JSON NULL AFTER description,  -- [{name,value}]
  ADD COLUMN spec_dims JSON NULL AFTER attributes,    -- [{name,values}]
  ADD COLUMN sku_specs JSON NULL AFTER spec_dims;     -- {"规格 id": {维度: 取值}}，待审版本生成时保留的规格
