package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// 商家商品管理（docs/platform/05 §3）与运营审核（06 A-PROD-02/04）。
// 状态机：draft/rejected →(提交) auditing →(审核) in_warehouse/rejected；in_warehouse ↔ on_sale（上下架）；on_sale →(强制下架) taken_down →(恢复) on_sale。
// 所有商家写操作按 shop_id 归属校验，商品不属于该店与不存在一律返回 NOT_FOUND。

const (
	maxPriceCents = 100_000_000 // 100 万元
	maxStock      = 999_999
	shelveLimit   = 200
	priceLimit    = 500
)

var productStatuses = []string{"on_sale", "in_warehouse", "auditing", "rejected", "taken_down", "draft"}

func (s *Service) productEvent(ctx context.Context, tx *sql.Tx, tag string, data map[string]any) error {
	// vc_product 是普通主题（docs/platform/10 §1），不设顺序键。
	_, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_product", Tag: tag, Type: "product." + tag, Data: data})
	return err
}

func idStr(id int64) string { return strconv.FormatInt(id, 10) }

// checkShopActive 拒绝冻结店铺的商品编辑、提交审核、改价与上架（docs/platform/06 A-MER-04），下架不受限。
// 商品写入依赖本库的店铺快照。新店尚未同步时暂缓写入。
func (s *Service) checkShopActive(ctx context.Context, shopID int64) error {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM shop WHERE id=?`, shopID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return errs.New(503, "SHOP_SYNC_PENDING", "店铺资料正在同步，请稍后重试")
	}
	if err != nil {
		return fmt.Errorf("product: 查询店铺状态: %w", err)
	}
	if status != "active" {
		return errs.Business("SHOP_FROZEN", "店铺已被冻结，暂时无法管理")
	}
	return nil
}

// ListMerchantProducts 店铺商品列表：索引 (shop_id, status, updated_at)，按更新时间倒序分页；counts 为各状态总数。
func (s *Service) ListMerchantProducts(ctx context.Context, req *product.MerchantProductsReq) (*product.MerchantProductsResp, error) {
	page, size := int(req.GetPage()), int(req.GetPageSize())
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 100 {
		size = 20
	}
	resp := &product.MerchantProductsResp{Items: []*product.MerchantProductRow{}, Counts: map[string]int32{}}
	for _, st := range productStatuses {
		resp.Counts[st] = 0
	}
	countRows, err := s.db.QueryContext(ctx, `SELECT status, COUNT(*) FROM spu WHERE shop_id=? GROUP BY status`, req.GetShopId())
	if err != nil {
		return nil, fmt.Errorf("product: 统计店铺商品: %w", err)
	}
	for countRows.Next() {
		var st string
		var n int32
		if err := countRows.Scan(&st, &n); err != nil {
			countRows.Close()
			return nil, err
		}
		resp.Counts[st] = n
	}
	if err := countRows.Close(); err != nil {
		return nil, err
	}
	where := " WHERE p.shop_id=?"
	args := []any{req.GetShopId()}
	if st := req.GetStatus(); st != "" {
		where += " AND p.status=?"
		args = append(args, st)
	}
	if q := strings.TrimSpace(req.GetQ()); q != "" {
		cond := "p.title LIKE ? OR EXISTS (SELECT 1 FROM sku k WHERE k.spu_id=p.id AND k.code=?)"
		args = append(args, "%"+q+"%", q)
		if id, err := strconv.ParseInt(q, 10, 64); err == nil {
			cond += " OR p.id=?"
			args = append(args, id)
		}
		where += " AND (" + cond + ")"
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM spu p`+where, args...).Scan(&resp.Total); err != nil {
		return nil, fmt.Errorf("product: 统计店铺商品: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.id, p.title, p.main_image, c.name, p.sales_count, p.status, p.reject_reason, p.updated_at,
EXISTS (SELECT 1 FROM spu_draft d WHERE d.spu_id=p.id)
FROM spu p JOIN category c ON c.id=p.category_id`+where+` ORDER BY p.updated_at DESC, p.id DESC LIMIT ? OFFSET ?`,
		append(args, size, (page-1)*size)...)
	if err != nil {
		return nil, fmt.Errorf("product: 查询店铺商品: %w", err)
	}
	defer rows.Close()
	index := map[int64]*product.MerchantProductRow{}
	ids := []any{}
	for rows.Next() {
		r := product.MerchantProductRow{SkuIds: []int64{}}
		var reason string
		var updated time.Time
		if err := rows.Scan(&r.Id, &r.Title, &r.Image, &r.Category, &r.Sales, &r.Status, &reason, &updated, &r.PendingReview); err != nil {
			return nil, err
		}
		if reason != "" {
			r.RejectReason = &reason
		}
		r.UpdatedAtMs = updated.UnixMilli()
		resp.Items = append(resp.Items, &r)
		index[r.Id] = &r
		ids = append(ids, r.Id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return resp, nil
	}
	skuRows, err := s.db.QueryContext(ctx, `SELECT spu_id, id, price_cents FROM sku WHERE status='active' AND spu_id IN (`+placeholders(len(ids))+`) ORDER BY id`, ids...)
	if err != nil {
		return nil, fmt.Errorf("product: 查询商品规格: %w", err)
	}
	defer skuRows.Close()
	for skuRows.Next() {
		var spuID, skuID, price int64
		if err := skuRows.Scan(&spuID, &skuID, &price); err != nil {
			return nil, err
		}
		r := index[spuID]
		if len(r.SkuIds) == 0 || price < r.MinPriceCents {
			r.MinPriceCents = price
		}
		r.MaxPriceCents = max(r.MaxPriceCents, price)
		r.SkuIds = append(r.SkuIds, skuID)
	}
	return resp, skuRows.Err()
}

func (s *Service) GetProductEdit(ctx context.Context, req *product.ShopProductReq) (*product.ProductEdit, error) {
	return loadEdit(ctx, s.db, req.GetShopId(), req.GetId())
}

// loadEdit 读取编辑数据；q 可以是 *sql.DB 或 *sql.Tx。精选商品可能没有 spu_detail 或图片为空，图片退回主图。
func loadEdit(ctx context.Context, q store.Querier, shopID, id int64) (*product.ProductEdit, error) {
	e := product.ProductEdit{Id: id, ShopId: shopID, Input: &product.ProductInput{Attributes: map[string]string{}, Skus: []*product.SkuInput{}}}
	in := e.Input
	var reason string
	var images, attrs, dims []byte
	err := q.QueryRowContext(ctx, `SELECT p.version, p.title, p.brand, p.category_id, p.subtitle, p.status, p.reject_reason, p.shipping_template_id,
COALESCE(d.description, ''), COALESCE(IF(JSON_LENGTH(d.images)>0, d.images, NULL), JSON_ARRAY(p.main_image)), COALESCE(d.attributes, JSON_ARRAY()), COALESCE(d.spec_dims, JSON_ARRAY())
FROM spu p LEFT JOIN spu_detail d ON d.spu_id=p.id WHERE p.id=? AND p.shop_id=?`, id, shopID).
		Scan(&e.Version, &in.Title, &in.Brand, &in.CategoryId, &in.Subtitle, &e.Status, &reason, &in.ShippingTemplateId,
			&in.Description, &images, &attrs, &dims)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("product: 查询编辑数据: %w", err)
	}
	if reason != "" {
		e.RejectReason = &reason
	}
	var attrList []*product.Attr
	if err := errors.Join(json.Unmarshal(images, &in.Images), json.Unmarshal(attrs, &attrList), json.Unmarshal(dims, &in.SpecDims)); err != nil {
		return nil, fmt.Errorf("product: 解析商品详情: %w", err)
	}
	for _, a := range attrList {
		in.Attributes[a.Name] = a.Value
	}
	rows, err := q.QueryContext(ctx, `SELECT id, spec, price_cents, available, code, weight_g FROM sku WHERE spu_id=? AND status='active' ORDER BY id`, id)
	if err != nil {
		return nil, fmt.Errorf("product: 查询规格: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sk product.SkuInput
		var skuID int64
		var spec []byte
		if err := rows.Scan(&skuID, &spec, &sk.PriceCents, &sk.Stock, &sk.Code, &sk.WeightG); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(spec, &sk.Spec); err != nil {
			return nil, fmt.Errorf("product: 解析规格: %w", err)
		}
		sk.Id = &skuID
		in.Skus = append(in.Skus, &sk)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// 迁移 0006 之前生成的待审版本没有品牌、副标题、详情、属性与规格（NULL），这些内容沿用线上值。
	draft := product.PendingRevision{Brand: new(string), Subtitle: new(string), Description: new(string), Attributes: map[string]string{}}
	var draftImages, draftAttrs, draftDims, draftSkus []byte
	var submitted time.Time
	err = q.QueryRowContext(ctx, `SELECT d.title, d.category_id, d.images, d.submitted_at, COALESCE(d.brand, p.brand), COALESCE(d.subtitle, p.subtitle),
COALESCE(d.description, sd.description, ''), COALESCE(d.attributes, sd.attributes, JSON_ARRAY()), COALESCE(d.spec_dims, sd.spec_dims, JSON_ARRAY()), COALESCE(d.sku_specs, JSON_OBJECT())
FROM spu_draft d JOIN spu p ON p.id=d.spu_id LEFT JOIN spu_detail sd ON sd.spu_id=d.spu_id WHERE d.spu_id=?`, id).
		Scan(&draft.Title, &draft.CategoryId, &draftImages, &submitted, draft.Brand, draft.Subtitle, draft.Description, &draftAttrs, &draftDims, &draftSkus)
	if errors.Is(err, sql.ErrNoRows) {
		return &e, nil
	}
	if err != nil {
		return nil, fmt.Errorf("product: 查询待审版本: %w", err)
	}
	var draftAttrList []*product.Attr
	if err := errors.Join(json.Unmarshal(draftImages, &draft.Images), json.Unmarshal(draftAttrs, &draftAttrList),
		json.Unmarshal(draftDims, &draft.SpecDims), json.Unmarshal(draftSkus, &draft.SkuSpecs)); err != nil {
		return nil, fmt.Errorf("product: 解析待审版本: %w", err)
	}
	for _, a := range draftAttrList {
		draft.Attributes[a.Name] = a.Value
	}
	draft.SubmittedAtMs = submitted.UnixMilli()
	e.PendingReview = &draft
	return &e, nil
}

// specDigest 返回规格组合的内容指纹：按规格维度顺序拼接“维度=取值”，与唯一索引 uk_spec (spu_id, spec_digest) 对应。
// complete 表示 spec 恰好覆盖每个维度且取值都在该维度的可选值内。
func specDigest(dims []*product.SpecDim, spec map[string]string) (digest string, complete bool) {
	complete = len(spec) == len(dims)
	parts := make([]string, len(dims))
	for j, d := range dims {
		v := spec[d.GetName()]
		complete = complete && v != "" && slices.Contains(d.GetValues(), v)
		parts[j] = d.GetName() + "=" + v
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x1f")))
	return hex.EncodeToString(sum[:]), complete
}

// checkedProduct 是校验通过、可直接写库的编辑数据。
type checkedProduct struct {
	title               string
	images, attrs, dims []byte
	specs               [][]byte
	digests             []string
}

// checkProduct 校验编辑数据：类目属性模板（必填仅在提交审核或修改已审核商品时校验）、规格组合唯一、价格与库存范围、图片数量。
// existing 是该商品当前有效规格（id → 价格），请求中带 id 的规格必须属于该商品。
func (s *Service) checkProduct(ctx context.Context, db store.Querier, in *product.ProductInput, requireAttributes bool, existing map[int64]int64) (*checkedProduct, error) {
	fields := map[string]string{}
	c := &checkedProduct{title: strings.TrimSpace(in.GetTitle())}
	if c.title == "" || utf8.RuneCountInString(c.title) > 60 {
		fields["title"] = "商品标题为 1–60 字"
	}
	if utf8.RuneCountInString(in.GetBrand()) > 64 {
		fields["brand"] = "品牌不能超过 64 字"
	}
	if utf8.RuneCountInString(in.GetSubtitle()) > 200 {
		fields["subtitle"] = "副标题不能超过 200 字"
	}
	if utf8.RuneCountInString(in.GetDescription()) > 2048 {
		fields["description"] = "详情不能超过 2048 字"
	}
	var template []byte
	err := db.QueryRowContext(ctx, `SELECT attribute_template FROM category WHERE id=?`, in.GetCategoryId()).Scan(&template)
	if errors.Is(err, sql.ErrNoRows) {
		fields["category_id"] = "请选择类目"
	} else if err != nil {
		return nil, fmt.Errorf("product: 查询类目: %w", err)
	}
	attrs := []*product.Attr{}
	if template == nil {
		// 未配置属性模板的类目不限制属性，按名称排序保存。
		names := make([]string, 0, len(in.GetAttributes()))
		for name, value := range in.GetAttributes() {
			if value != "" {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			attrs = append(attrs, &product.Attr{Name: name, Value: in.GetAttributes()[name]})
		}
	} else {
		var tpl []*product.CategoryAttribute
		if err := json.Unmarshal(template, &tpl); err != nil {
			return nil, fmt.Errorf("product: 解析类目属性模板: %w", err)
		}
		known := map[string]bool{}
		for _, a := range tpl {
			known[a.Name] = true
			value := in.GetAttributes()[a.Name]
			if value == "" {
				if a.Required && requireAttributes {
					fields["attributes."+a.Name] = a.Name + "为必填"
				}
				continue
			}
			values := []string{value}
			if a.InputType == "multi_select" {
				values = strings.Split(value, ",")
			}
			for _, v := range values {
				if len(a.Options) > 0 && !slices.Contains(a.Options, v) {
					fields["attributes."+a.Name] = a.Name + "的取值不在可选范围内"
				}
			}
			attrs = append(attrs, &product.Attr{Name: a.Name, Value: value})
		}
		for name := range in.GetAttributes() {
			if !known[name] {
				fields["attributes."+name] = "类目没有「" + name + "」属性"
			}
		}
	}
	dims := in.GetSpecDims()
	if len(dims) == 0 || len(dims) > 3 {
		fields["spec_dims"] = "规格维度为 1–3 个"
	}
	if len(in.GetSkus()) == 0 {
		fields["skus"] = "至少需要一个规格"
	}
	seenSpec, seenID := map[string]bool{}, map[int64]bool{}
	for i, sk := range in.GetSkus() {
		key := fmt.Sprintf("skus.%d.", i)
		digest, complete := specDigest(dims, sk.GetSpec())
		switch {
		case !complete:
			fields[key+"spec"] = "规格取值不完整"
		case seenSpec[digest]:
			fields[key+"spec"] = "规格组合重复"
		}
		seenSpec[digest] = true
		if sk.IsSetId() {
			if _, ok := existing[sk.GetId()]; !ok || seenID[sk.GetId()] {
				fields[key+"id"] = "规格不存在"
			}
			seenID[sk.GetId()] = true
		}
		if sk.GetPriceCents() < 1 || sk.GetPriceCents() > maxPriceCents {
			fields[key+"price_cents"] = "价格应在 0.01 – 1,000,000 元之间"
		}
		if sk.GetStock() < 0 || sk.GetStock() > maxStock {
			fields[key+"stock"] = "库存应为 0 – 999,999 的整数"
		}
		if sk.GetWeightG() < 0 || sk.GetWeightG() > 1_000_000 {
			fields[key+"weight_g"] = "重量应在 0 – 1,000,000 克之间"
		}
		if utf8.RuneCountInString(sk.GetCode()) > 64 {
			fields[key+"code"] = "编码不能超过 64 字"
		}
		spec, err := json.Marshal(sk.GetSpec())
		if err != nil {
			return nil, fmt.Errorf("product: 序列化规格: %w", err)
		}
		c.specs = append(c.specs, spec)
		c.digests = append(c.digests, digest)
	}
	if in.GetShippingTemplateId() <= 0 {
		fields["shipping_template_id"] = "请选择运费模板"
	}
	images := in.GetImages()
	if len(images) == 0 || len(images) > 9 || slices.ContainsFunc(images, func(v string) bool { return v == "" || len(v) > 255 }) {
		fields["images"] = "请上传 1–9 张商品图"
	}
	if len(fields) > 0 {
		return nil, errs.Invalid("商品信息有误，请按提示修改").With("fields", fields)
	}
	if c.images, err = json.Marshal(images); err != nil {
		return nil, err
	}
	if c.attrs, err = json.Marshal(attrs); err != nil {
		return nil, err
	}
	if c.dims, err = json.Marshal(dims); err != nil {
		return nil, err
	}
	return c, nil
}

// logPrice 写价格变更日志并发布 product.price_changed（降价提醒、购物车提示、托管任务）。
func (s *Service) logPrice(ctx context.Context, tx *sql.Tx, skuID, spuID, oldCents, newCents int64, actor string) error {
	id, err := s.ids.Next()
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO price_change_log (id, sku_id, spu_id, old_cents, new_cents, actor, created_at)
VALUES (?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, skuID, spuID, oldCents, newCents, actor); err != nil {
		return err
	}
	return s.productEvent(ctx, tx, "price_changed", map[string]any{
		"spu_id": idStr(spuID), "sku_id": idStr(skuID), "old_price_cents": oldCents, "new_price_cents": newCents,
	})
}

// writeSkus 按请求整体替换规格：带 id 的更新、无 id 的新建、未出现的标记删除（保留行供历史订单引用）。
// 先把保留规格的指纹改成临时值，规格互换取值时不会撞唯一索引；删除的规格指纹改为带 id 的墓碑值，以便以后重新添加同一组合。
func (s *Service) writeSkus(ctx context.Context, tx *sql.Tx, shopID, spuID int64, skus []*product.SkuInput, c *checkedProduct, existing map[int64]int64, actor string) error {
	kept := map[int64]bool{}
	for _, sk := range skus {
		if sk.IsSetId() {
			kept[sk.GetId()] = true
		}
	}
	for id := range existing {
		if !kept[id] {
			if _, err := tx.ExecContext(ctx, `UPDATE sku SET status='deleted', spec_digest=CONCAT('deleted:', id) WHERE id=?`, id); err != nil {
				return err
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sku SET spec_digest=CONCAT('tmp:', id) WHERE spu_id=? AND status='active'`, spuID); err != nil {
		return err
	}
	for i, sk := range skus {
		if sk.IsSetId() {
			if _, err := tx.ExecContext(ctx, `UPDATE sku SET spec=?, spec_digest=?, price_cents=?, code=IF(?='', code, ?), weight_g=COALESCE(?, weight_g) WHERE id=?`,
				c.specs[i], c.digests[i], sk.GetPriceCents(), sk.GetCode(), sk.GetCode(), sk.WeightG, sk.GetId()); err != nil {
				return err
			}
			if old := existing[sk.GetId()]; old != sk.GetPriceCents() {
				if err := s.logPrice(ctx, tx, sk.GetId(), spuID, old, sk.GetPriceCents(), actor); err != nil {
					return err
				}
			}
			continue
		}
		id, err := s.ids.Next()
		if err != nil {
			return err
		}
		code := sk.GetCode()
		if code == "" {
			code = idStr(id)
		}
		// available 只是初始库存的冗余副本，可售数以 inventory 为准（inventory 消费 product.skus_changed 建库存行）。
		if _, err := tx.ExecContext(ctx, `INSERT INTO sku (id, spu_id, shop_id, spec, spec_digest, price_cents, available, code, weight_g, status)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'active')`, id, spuID, shopID, c.specs[i], c.digests[i], sk.GetPriceCents(), sk.GetStock(), code, sk.GetWeightG()); err != nil {
			return err
		}
	}
	return nil
}

// publishSkus 在保存商品的事务内发布规格快照 product.skus_changed，inventory 据此建库存行、标记已删除规格。
// 快照是保存后全部现存规格（初始库存）与该商品全部已删除规格，version 为保存后的商品版本：
// inventory 只应用比已处理版本更新的快照，乱序到达或跳过中间版本都不会复活或漏删规格；已有库存行由 inventory 保持不变。
func (s *Service) publishSkus(ctx context.Context, tx *sql.Tx, shopID, spuID, version int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, available, status FROM sku WHERE spu_id=? ORDER BY id`, spuID)
	if err != nil {
		return err
	}
	items, retired := []map[string]any{}, []string{}
	for rows.Next() {
		var id int64
		var available int32
		var status string
		if err := rows.Scan(&id, &available, &status); err != nil {
			rows.Close()
			return err
		}
		if status == "active" {
			items = append(items, map[string]any{"sku_id": idStr(id), "available": available})
		} else {
			retired = append(retired, idStr(id))
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	return s.productEvent(ctx, tx, "skus_changed", map[string]any{
		"shop_id": idStr(shopID), "spu_id": idStr(spuID), "version": version, "items": items, "retired_sku_ids": retired,
	})
}

// useShippingTemplate 在保存商品的事务内登记并锁定运费模板引用：模板须属于本店且未删除（退役）。
// 模板第一次被引用时按本次 shop_id 登记归属（模板本体在 merchant 库，归属由网关先向 merchant 校验）。
// 共享锁持有到事务提交：RetireShippingTemplate 的排他锁要等本次保存提交后才能统计引用，统计结果包含本次保存。
func useShippingTemplate(ctx context.Context, tx *sql.Tx, shopID, templateID int64) error {
	if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO shipping_template_ref (id, shop_id) VALUES (?, ?)`, templateID, shopID); err != nil {
		return err
	}
	var owner int64
	var retired bool
	if err := tx.QueryRowContext(ctx, `SELECT shop_id, retired_at IS NOT NULL FROM shipping_template_ref WHERE id=? FOR SHARE`, templateID).Scan(&owner, &retired); err != nil {
		return err
	}
	if owner != shopID || retired {
		return errs.Invalid("商品信息有误，请按提示修改").With("fields", map[string]string{"shipping_template_id": "运费模板不存在或已删除"})
	}
	return nil
}

// SaveProduct 保存草稿：id 缺省为新建（draft，version 1）；更新要求 version 一致，审核中的商品不能修改。
// 已审核的商品（在售、在库、被强制下架）修改标题、类目、图片、品牌、副标题、详情、属性、规格名称或取值时，整体写入待审版本，
// 线上保持审核过的版本（docs/platform/05 M-PROD-03）；价格、库存、编码、运费模板与删除规格立即生效。
// 规格名称或取值进入待审版本时不能同时新增规格：新规格的取值本身也要先审核。
// 在库与被下架的商品也走待审版本：否则商家可先下架、改内容、再上架绕过审核。
func (s *Service) SaveProduct(ctx context.Context, req *product.SaveProductReq) (*product.ProductEdit, error) {
	if err := s.checkShopActive(ctx, req.GetShopId()); err != nil {
		return nil, err
	}
	in := req.GetInput()
	if !req.IsSetId() {
		c, err := s.checkProduct(ctx, s.db, in, false, nil)
		if err != nil {
			return nil, err
		}
		id, err := s.ids.Next()
		if err != nil {
			return nil, err
		}
		err = s.writeTx(ctx, func(tx *sql.Tx) error {
			if err := useShippingTemplate(ctx, tx, req.GetShopId(), in.GetShippingTemplateId()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO spu (id, shop_id, category_id, title, brand, subtitle, main_image, status, shipping_template_id, version, source, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 'draft', ?, 1, 'merchant', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
				id, req.GetShopId(), in.GetCategoryId(), c.title, in.GetBrand(), in.GetSubtitle(), in.GetImages()[0], in.GetShippingTemplateId()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO spu_detail (spu_id, images, description, highlights, attributes, spec_dims) VALUES (?, ?, ?, '[]', ?, ?)`,
				id, c.images, in.GetDescription(), c.attrs, c.dims); err != nil {
				return err
			}
			if err := s.writeSkus(ctx, tx, req.GetShopId(), id, in.GetSkus(), c, nil, req.GetActor()); err != nil {
				return err
			}
			return s.publishSkus(ctx, tx, req.GetShopId(), id, 1)
		})
		if err != nil {
			if _, ok := errs.As(err); ok {
				return nil, err
			}
			return nil, fmt.Errorf("product: 新建商品: %w", err)
		}
		return loadEdit(ctx, s.db, req.GetShopId(), id)
	}
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var status, title, brand, subtitle, description string
		var version, categoryID int64
		var onlineImages, onlineAttrs, onlineDims []byte
		err := tx.QueryRowContext(ctx, `SELECT p.status, p.version, p.title, p.category_id, p.brand, p.subtitle, COALESCE(IF(JSON_LENGTH(d.images)>0, d.images, NULL), JSON_ARRAY(p.main_image)),
COALESCE(d.description, ''), COALESCE(d.attributes, JSON_ARRAY()), COALESCE(d.spec_dims, JSON_ARRAY())
FROM spu p LEFT JOIN spu_detail d ON d.spu_id=p.id WHERE p.id=? AND p.shop_id=? FOR UPDATE`, req.GetId(), req.GetShopId()).
			Scan(&status, &version, &title, &categoryID, &brand, &subtitle, &onlineImages, &description, &onlineAttrs, &onlineDims)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if version != req.GetVersion() {
			return errs.VersionMismatch.With("current_version", version)
		}
		if status == "auditing" {
			return errs.New(http.StatusConflict, "CONFLICT", "商品正在审核，审核结束后再修改").With("current_status", status)
		}
		existing := map[int64]int64{}
		specs, digests := map[int64][]byte{}, map[int64]string{}
		rows, err := tx.QueryContext(ctx, `SELECT id, price_cents, spec, spec_digest FROM sku WHERE spu_id=? AND status='active' FOR UPDATE`, req.GetId())
		if err != nil {
			return err
		}
		for rows.Next() {
			var id, price int64
			var spec []byte
			var digest string
			if err := rows.Scan(&id, &price, &spec, &digest); err != nil {
				rows.Close()
				return err
			}
			existing[id], specs[id], digests[id] = price, spec, digest
		}
		if err := rows.Close(); err != nil {
			return err
		}
		// 草稿与被驳回的商品还没有审核过的内容，其余（审核中已在上面拒绝）都是审核过的内容。
		reviewed := status == "on_sale" || status == "in_warehouse" || status == "taken_down"
		c, err := s.checkProduct(ctx, tx, in, reviewed, existing)
		if err != nil {
			return err
		}
		if err := useShippingTemplate(ctx, tx, req.GetShopId(), in.GetShippingTemplateId()); err != nil {
			return err
		}
		var online []string
		if err := json.Unmarshal(onlineImages, &online); err != nil {
			return err
		}
		// 线上展示的内容；已审核商品修改需要审核的内容时整体写入待审版本，线上保持原值。
		outTitle, outCategory, outImages, outMain := c.title, in.GetCategoryId(), c.images, in.GetImages()[0]
		outBrand, outSubtitle, outDescription, outAttrs, outDims := in.GetBrand(), in.GetSubtitle(), in.GetDescription(), c.attrs, c.dims
		if reviewed {
			var onlineAttrList, attrList []*product.Attr
			var dims []*product.SpecDim
			if err := errors.Join(json.Unmarshal(onlineAttrs, &onlineAttrList), json.Unmarshal(c.attrs, &attrList), json.Unmarshal(onlineDims, &dims)); err != nil {
				return err
			}
			// 属性按名称比较（保存时按类目模板或名称重新排序）；规格维度按序列化结果比较，维度与取值的顺序也是展示内容。
			onlineAttrMap, attrMap := map[string]string{}, map[string]string{}
			for _, a := range onlineAttrList {
				onlineAttrMap[a.Name] = a.Value
			}
			for _, a := range attrList {
				attrMap[a.Name] = a.Value
			}
			normDims, err := json.Marshal(dims)
			if err != nil {
				return err
			}
			specChanged := !bytes.Equal(normDims, c.dims)
			skuSpecs := map[int64]map[string]string{}
			for _, sk := range in.GetSkus() {
				if !sk.IsSetId() {
					continue
				}
				var spec map[string]string
				if err := json.Unmarshal(specs[sk.GetId()], &spec); err != nil {
					return err
				}
				specChanged = specChanged || !maps.Equal(spec, sk.GetSpec())
				skuSpecs[sk.GetId()] = sk.GetSpec()
			}
			if specChanged || c.title != title || in.GetCategoryId() != categoryID || !slices.Equal(online, in.GetImages()) ||
				in.GetBrand() != brand || in.GetSubtitle() != subtitle || in.GetDescription() != description || !maps.Equal(onlineAttrMap, attrMap) {
				fields := map[string]string{}
				for i, sk := range in.GetSkus() {
					if specChanged && !sk.IsSetId() {
						fields[fmt.Sprintf("skus.%d.spec", i)] = "规格名称或取值修改待审核，审核通过后再新增规格"
					}
				}
				if len(fields) > 0 {
					return errs.Invalid("商品信息有误，请按提示修改").With("fields", fields)
				}
				pendingSkus, err := json.Marshal(skuSpecs)
				if err != nil {
					return err
				}
				// 覆盖稿件或上一稿处理后立即重提，提交时间都至少比旧稿晚 1 毫秒。
				if _, err := tx.ExecContext(ctx, `INSERT INTO spu_draft (spu_id, title, category_id, images, brand, subtitle, description, attributes, spec_dims, sku_specs, submitted_at)
SELECT id, ?, ?, ?, ?, ?, ?, ?, ?, ?, GREATEST(UTC_TIMESTAMP(3), COALESCE(last_reviewed_revision_at + INTERVAL 1000 MICROSECOND, UTC_TIMESTAMP(3)))
FROM spu WHERE id=?
ON DUPLICATE KEY UPDATE title=VALUES(title), category_id=VALUES(category_id), images=VALUES(images), brand=VALUES(brand), subtitle=VALUES(subtitle),
description=VALUES(description), attributes=VALUES(attributes), spec_dims=VALUES(spec_dims), sku_specs=VALUES(sku_specs),
submitted_at=GREATEST(VALUES(submitted_at), submitted_at + INTERVAL 1000 MICROSECOND)`,
					c.title, in.GetCategoryId(), c.images, in.GetBrand(), in.GetSubtitle(), in.GetDescription(), c.attrs, c.dims, pendingSkus, req.GetId()); err != nil {
					return err
				}
				outTitle, outCategory, outImages, outMain = title, categoryID, onlineImages, online[0]
				outBrand, outSubtitle, outDescription, outAttrs, outDims = brand, subtitle, description, onlineAttrs, onlineDims
				// 保留的规格写回线上取值与指纹，价格与编码仍按本次请求更新。
				for i, sk := range in.GetSkus() {
					if sk.IsSetId() {
						c.specs[i], c.digests[i] = specs[sk.GetId()], digests[sk.GetId()]
					}
				}
				if err := s.productEvent(ctx, tx, "audit_requested", map[string]any{"spu_id": idStr(req.GetId()), "shop_id": idStr(req.GetShopId()), "revision": true}); err != nil {
					return err
				}
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spu SET category_id=?, title=?, brand=?, subtitle=?, main_image=?, shipping_template_id=?, version=version+1, updated_at=UTC_TIMESTAMP(3)
WHERE id=?`, outCategory, outTitle, outBrand, outSubtitle, outMain, in.GetShippingTemplateId(), req.GetId()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO spu_detail (spu_id, images, description, highlights, attributes, spec_dims) VALUES (?, ?, ?, '[]', ?, ?)
ON DUPLICATE KEY UPDATE images=VALUES(images), description=VALUES(description), attributes=VALUES(attributes), spec_dims=VALUES(spec_dims)`,
			req.GetId(), outImages, outDescription, outAttrs, outDims); err != nil {
			return err
		}
		if err := s.writeSkus(ctx, tx, req.GetShopId(), req.GetId(), in.GetSkus(), c, existing, req.GetActor()); err != nil {
			return err
		}
		return s.publishSkus(ctx, tx, req.GetShopId(), req.GetId(), version+1)
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("product: 保存商品: %w", err)
	}
	return loadEdit(ctx, s.db, req.GetShopId(), req.GetId())
}

// SubmitProduct 提交审核：draft/rejected → auditing，校验必填属性，同事务发布 product.audit_requested。
func (s *Service) SubmitProduct(ctx context.Context, req *product.SubmitProductReq) (*product.ProductEdit, error) {
	if err := s.checkShopActive(ctx, req.GetShopId()); err != nil {
		return nil, err
	}
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var status string
		var version int64
		err := tx.QueryRowContext(ctx, `SELECT status, version FROM spu WHERE id=? AND shop_id=? FOR UPDATE`, req.GetId(), req.GetShopId()).Scan(&status, &version)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if version != req.GetVersion() {
			return errs.VersionMismatch.With("current_version", version)
		}
		if status != "draft" && status != "rejected" {
			return errs.New(http.StatusConflict, "CONFLICT", "只有草稿或被驳回的商品可以提交审核").With("current_status", status)
		}
		e, err := loadEdit(ctx, tx, req.GetShopId(), req.GetId())
		if err != nil {
			return err
		}
		existing := map[int64]int64{}
		for _, sk := range e.Input.Skus {
			existing[sk.GetId()] = sk.GetPriceCents()
		}
		if _, err := s.checkProduct(ctx, tx, e.Input, true, existing); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spu SET status='auditing', reject_reason='', version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, req.GetId()); err != nil {
			return err
		}
		return s.productEvent(ctx, tx, "audit_requested", map[string]any{"spu_id": idStr(req.GetId()), "shop_id": idStr(req.GetShopId())})
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("product: 提交审核: %w", err)
	}
	return loadEdit(ctx, s.db, req.GetShopId(), req.GetId())
}

func failed(id int64, code, message string) *product.BatchItem {
	return &product.BatchItem{Id: id, Ok: false, Code: &code, Message: &message}
}

// BatchShelve 批量上下架（≤ 200），逐条返回结果；上架要求审核通过（in_warehouse）且有可售库存，已是目标状态视为成功。
func (s *Service) BatchShelve(ctx context.Context, req *product.BatchShelveReq) (*product.BatchResults, error) {
	if len(req.GetSpuIds()) == 0 || len(req.GetSpuIds()) > shelveLimit {
		return nil, errs.Invalid(fmt.Sprintf("每次处理 1–%d 条", shelveLimit))
	}
	to, from := "in_warehouse", "on_sale"
	if req.GetOnSale() {
		to, from = "on_sale", "in_warehouse"
		if err := s.checkShopActive(ctx, req.GetShopId()); err != nil {
			return nil, err
		}
	}
	results := []*product.BatchItem{}
	for _, id := range req.GetSpuIds() {
		var status string
		err := s.db.QueryRowContext(ctx, `SELECT status FROM spu WHERE id=? AND shop_id=?`, id, req.GetShopId()).Scan(&status)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			results = append(results, failed(id, "NOT_FOUND", "商品不存在"))
			continue
		case err != nil:
			return nil, fmt.Errorf("product: 查询商品状态: %w", err)
		case status == to:
			results = append(results, &product.BatchItem{Id: id, Ok: true})
			continue
		case req.GetOnSale() && status != from:
			results = append(results, failed(id, "NOT_APPROVED", "审核通过的商品才能上架"))
			continue
		case req.GetOnSale() && !slices.Contains(req.GetInStockSpuIds(), id):
			results = append(results, failed(id, "OUT_OF_STOCK", "没有可售库存"))
			continue
		case !req.GetOnSale() && status != from:
			results = append(results, failed(id, "NOT_ON_SALE", "商品不在售"))
			continue
		}
		var n int64
		err = s.writeTx(ctx, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(ctx, `UPDATE spu SET status=?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=? AND shop_id=? AND status=?`,
				to, id, req.GetShopId(), from)
			n, err = store.Affected(res, err)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("product: 上下架: %w", err)
		}
		if n == 0 {
			results = append(results, failed(id, "CONFLICT", "状态已变化，请刷新后重试"))
			continue
		}
		results = append(results, &product.BatchItem{Id: id, Ok: true})
	}
	return &product.BatchResults{Results: results}, nil
}

// BatchPrice 批量改价（≤ 500），逐条独立事务；价格变化写变更日志并发布 product.price_changed。
func (s *Service) BatchPrice(ctx context.Context, req *product.BatchPriceReq) (*product.BatchResults, error) {
	if len(req.GetItems()) == 0 || len(req.GetItems()) > priceLimit {
		return nil, errs.Invalid(fmt.Sprintf("每次处理 1–%d 条", priceLimit))
	}
	if err := s.checkShopActive(ctx, req.GetShopId()); err != nil {
		return nil, err
	}
	results := []*product.BatchItem{}
	for _, item := range req.GetItems() {
		var result *product.BatchItem
		err := s.writeTx(ctx, func(tx *sql.Tx) error {
			var spuID, old int64
			// 与商品保存/审核一致，先锁 SPU，再锁 SKU；子查询只读规格归属。
			err := tx.QueryRowContext(ctx, `SELECT id FROM spu WHERE id=(SELECT spu_id FROM sku WHERE id=? AND status='active')
 AND shop_id=? FOR UPDATE`, item.GetSkuId(), req.GetShopId()).Scan(&spuID)
			if err == nil {
				err = tx.QueryRowContext(ctx, `SELECT price_cents FROM sku WHERE id=? AND spu_id=? AND status='active' FOR UPDATE`, item.GetSkuId(), spuID).Scan(&old)
			}
			switch {
			case errors.Is(err, sql.ErrNoRows):
				result = failed(item.GetSkuId(), "NOT_FOUND", "规格不存在")
				return nil
			case err != nil:
				return err
			case item.GetPriceCents() < 1 || item.GetPriceCents() > maxPriceCents:
				result = failed(item.GetSkuId(), "INVALID_ARGUMENT", "价格应在 0.01 – 1,000,000 元之间")
				return nil
			}
			result = &product.BatchItem{Id: item.GetSkuId(), Ok: true}
			if old == item.GetPriceCents() {
				return nil
			}
			if _, err := tx.ExecContext(ctx, `UPDATE sku SET price_cents=? WHERE id=?`, item.GetPriceCents(), item.GetSkuId()); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE spu SET version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, spuID); err != nil {
				return err
			}
			return s.logPrice(ctx, tx, item.GetSkuId(), spuID, old, item.GetPriceCents(), req.GetActor())
		})
		if err != nil {
			return nil, fmt.Errorf("product: 改价: %w", err)
		}
		results = append(results, result)
	}
	return &product.BatchResults{Results: results}, nil
}

func int64Args(ids []int64) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// ListMerchantSkus 店铺内规格：按商品、按规格（含已删除规格，库存行仍需显示）或按关键词（标题包含或编码相等）；只返回属于该店的，最多 500 条。
func (s *Service) ListMerchantSkus(ctx context.Context, req *product.MerchantSkusReq) (*product.MerchantSkusResp, error) {
	return listMerchantSkus(ctx, s.db, req)
}

func listMerchantSkus(ctx context.Context, db store.Querier, req *product.MerchantSkusReq) (*product.MerchantSkusResp, error) {
	var where string
	var args []any
	switch {
	case len(req.GetSpuIds()) > 0:
		if len(req.GetSpuIds()) > shelveLimit {
			return nil, errs.Invalid(fmt.Sprintf("一次最多查询 %d 个商品", shelveLimit))
		}
		where = ` WHERE p.shop_id=? AND k.status='active' AND k.spu_id IN (` + placeholders(len(req.GetSpuIds())) + `)`
		args = append([]any{req.GetShopId()}, int64Args(req.GetSpuIds())...)
	case len(req.GetSkuIds()) > 0:
		if len(req.GetSkuIds()) > priceLimit {
			return nil, errs.Invalid(fmt.Sprintf("一次最多查询 %d 个规格", priceLimit))
		}
		where = ` WHERE p.shop_id=? AND k.id IN (` + placeholders(len(req.GetSkuIds())) + `)`
		args = append([]any{req.GetShopId()}, int64Args(req.GetSkuIds())...)
	case strings.TrimSpace(req.GetQ()) != "":
		q := strings.TrimSpace(req.GetQ())
		where = ` WHERE p.shop_id=? AND k.status='active' AND (p.title LIKE ? OR k.code=?)`
		args = []any{req.GetShopId(), "%" + q + "%", q}
	default:
		return nil, errs.Invalid("请指定商品、规格或关键词")
	}
	rows, err := db.QueryContext(ctx, merchantSkuSelect+where+` ORDER BY k.spu_id, k.id LIMIT 500`, args...)
	if err != nil {
		return nil, fmt.Errorf("product: 查询店铺规格: %w", err)
	}
	defer rows.Close()
	items, err := readMerchantSkus(rows)
	return &product.MerchantSkusResp{Items: items}, err
}

const merchantSkuSelect = `SELECT k.id, k.spu_id, p.title, p.main_image, k.spec, COALESCE(d.spec_dims, JSON_ARRAY()), k.price_cents, k.code,
IF(k.status='active', p.status, 'deleted'),p.version
FROM sku k JOIN spu p ON p.id=k.spu_id LEFT JOIN spu_detail d ON d.spu_id=p.id`

func (s *Service) ListFlashCandidates(ctx context.Context, req *product.FlashCandidateQuery) (*product.FlashCandidatePage, error) {
	if req.ShopId <= 0 || req.Offset < 0 || req.Limit < 1 || req.Limit > 100 || len(req.Q) > 256 {
		return nil, errs.Invalid("规格筛选或分页无效")
	}
	where := " WHERE p.shop_id=? AND p.status='on_sale' AND k.status='active'"
	args := []any{req.ShopId}
	if q := strings.TrimSpace(req.Q); q != "" {
		where += " AND (LOCATE(?,p.title)>0 OR LOCATE(?,CAST(k.spec AS CHAR))>0 OR k.code=? OR CAST(k.id AS CHAR)=?)"
		args = append(args, q, q, q, q)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	page := new(product.FlashCandidatePage)
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sku k JOIN spu p ON p.id=k.spu_id"+where, args...).Scan(&page.Total); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, merchantSkuSelect+where+" ORDER BY k.spu_id,k.id LIMIT ? OFFSET ?", append(args, req.Limit, req.Offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	page.Items, err = readMerchantSkus(rows)
	if err != nil {
		return nil, err
	}
	return page, tx.Commit()
}
func readMerchantSkus(rows *sql.Rows) ([]*product.MerchantSku, error) {
	items := []*product.MerchantSku{}
	for rows.Next() {
		var m product.MerchantSku
		var spec string
		var dims []byte
		var version int64
		if err := rows.Scan(&m.SkuId, &m.SpuId, &m.Title, &m.Image, &spec, &dims, &m.PriceCents, &m.Code, &m.Status, &version); err != nil {
			return nil, err
		}
		m.Version = &version
		label, err := specLabel(spec, dims)
		if err != nil {
			return nil, err
		}
		m.SpecLabel = label
		items = append(items, &m)
	}
	return items, rows.Err()
}

// CountTemplateUsage 统计本店运费模板被商品引用的件数，供模板列表展示；删除前的引用检查以 RetireShippingTemplate 为准。
// 按模板统计所有引用它的商品（含修复前跨店引用的旧数据），只统计登记在本店名下的模板。
func (s *Service) CountTemplateUsage(ctx context.Context, req *product.TemplateUsageReq) (*product.TemplateUsageResp, error) {
	resp := &product.TemplateUsageResp{UsedBy: map[int64]int32{}}
	if len(req.GetTemplateIds()) == 0 {
		return resp, nil
	}
	for _, id := range req.GetTemplateIds() {
		resp.UsedBy[id] = 0
	}
	rows, err := s.db.QueryContext(ctx, `SELECT p.shipping_template_id, COUNT(*) FROM spu p JOIN shipping_template_ref r ON r.id=p.shipping_template_id AND r.shop_id=?
WHERE p.shipping_template_id IN (`+placeholders(len(req.GetTemplateIds()))+`) GROUP BY p.shipping_template_id`, append([]any{req.GetShopId()}, int64Args(req.GetTemplateIds())...)...)
	if err != nil {
		return nil, fmt.Errorf("product: 统计运费模板引用: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int32
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		resp.UsedBy[id] = n
	}
	return resp, rows.Err()
}

// RetireShippingTemplate 删除运费模板前由网关调用（docs/platform/05 M-SHOP-04）：仍有商品引用时返回 TEMPLATE_IN_USE，
// 否则标记退役，此后保存商品不能再引用它；网关在退役成功后再调用 merchant DeleteShippingTemplate。已退役时重复调用直接成功。
// 排他锁与 SaveProduct 的共享锁互斥：正在保存的商品提交后才统计引用；退役先提交时，保存在加锁读取时看到已退役并被拒绝。
func (s *Service) RetireShippingTemplate(ctx context.Context, req *product.TemplateReq) (*product.Empty, error) {
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		// ON DUPLICATE KEY UPDATE 对已有行直接加排他锁；先加共享锁再升级，两个并发退役会互相死锁。
		if _, err := tx.ExecContext(ctx, `INSERT INTO shipping_template_ref (id, shop_id) VALUES (?, ?) ON DUPLICATE KEY UPDATE id=id`, req.GetId(), req.GetShopId()); err != nil {
			return err
		}
		var owner int64
		if err := tx.QueryRowContext(ctx, `SELECT shop_id FROM shipping_template_ref WHERE id=? FOR UPDATE`, req.GetId()).Scan(&owner); err != nil {
			return err
		}
		if owner != req.GetShopId() {
			return errs.NotFound
		}
		// 模板 id 全局唯一，统计所有店铺的商品，修复前跨店引用的旧数据也会挡住删除。
		var n int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM spu WHERE shipping_template_id=?`, req.GetId()).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return errs.New(http.StatusConflict, "TEMPLATE_IN_USE", fmt.Sprintf("有 %d 件商品正在使用这个模板，不能删除", n)).With("used_by", n)
		}
		_, err := tx.ExecContext(ctx, `UPDATE shipping_template_ref SET retired_at=COALESCE(retired_at, UTC_TIMESTAMP(3)) WHERE id=?`, req.GetId())
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("product: 退役运费模板: %w", err)
	}
	return &product.Empty{}, nil
}

// AuditProducts 运营审核（1–50 件）：审核中的商品通过进入仓库、驳回写原因；已审核商品的待审版本通过时整体覆盖线上内容
// （标题、类目、图片、品牌、副标题、详情、属性、规格维度与规格取值），驳回时丢弃。
// 新商品（含重提）按商品版本核对；修改稿必须匹配提交时间，带商品版本时也核对版本。
// 每件独立事务，在行锁内核对，决定成功才发布 product.audit_decided。
func (s *Service) AuditProducts(ctx context.Context, req *product.AuditProductsReq) (*product.BatchResults, error) {
	if len(req.GetSpuIds()) == 0 || len(req.GetSpuIds()) > 50 {
		return nil, errs.Invalid("请选择 1–50 件商品")
	}
	reason := strings.TrimSpace(req.GetReason())
	if !req.GetApprove() && (reason == "" || utf8.RuneCountInString(reason) > 200) {
		return nil, errs.InvalidField("reason", "驳回原因为 1–200 字")
	}
	if req.GetApprove() {
		reason = ""
	}
	results := []*product.BatchItem{}
	for _, id := range req.GetSpuIds() {
		var result *product.BatchItem
		err := s.writeTx(ctx, func(tx *sql.Tx) error {
			var shopID, version int64
			var status string
			err := tx.QueryRowContext(ctx, `SELECT shop_id, status, version FROM spu WHERE id=? FOR UPDATE`, id).Scan(&shopID, &status, &version)
			if errors.Is(err, sql.ErrNoRows) {
				result = failed(id, "NOT_FOUND", "商品不存在")
				return nil
			}
			if err != nil {
				return err
			}
			seenVersion, hasVersion := req.GetVersions()[id]
			seenRevision, hasRevision := req.GetRevisionSubmittedAtMs()[id]
			revision := false
			if status == "auditing" {
				if hasRevision || !hasVersion || seenVersion != version {
					result = failed(id, "VERSION_MISMATCH", errs.VersionMismatch.Message)
					return nil
				}
				to := "rejected"
				if req.GetApprove() {
					to = "in_warehouse"
				}
				if _, err := tx.ExecContext(ctx, `UPDATE spu SET status=?, reject_reason=?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, to, reason, id); err != nil {
					return err
				}
			} else {
				var submitted time.Time
				var skuSpecs, draftDims []byte
				err := tx.QueryRowContext(ctx, `SELECT submitted_at, COALESCE(sku_specs, JSON_OBJECT()), spec_dims FROM spu_draft WHERE spu_id=? FOR UPDATE`, id).
					Scan(&submitted, &skuSpecs, &draftDims)
				if errors.Is(err, sql.ErrNoRows) {
					result = failed(id, "CONFLICT", "已被其他审核员处理")
					return nil
				}
				if err != nil {
					return err
				}
				// submitted_at 为 DATETIME(3)，与毫秒时间戳精确比较；不一致时什么都不改。
				if !hasRevision || !submitted.Equal(time.UnixMilli(seenRevision)) || hasVersion && seenVersion != version {
					result = failed(id, "REVISION_CHANGED", "商家刚更新了待审内容，请刷新后重新审核")
					return nil
				}
				revision = true
				if req.GetApprove() {
					// 迁移 0006 之前的待审版本没有规格维度（NULL），规格保持不变。
					if draftDims != nil {
						ok, err := applyDraftSpecs(ctx, tx, id, draftDims, skuSpecs)
						if err != nil {
							return err
						}
						if !ok {
							result = failed(id, "SPEC_CONFLICT", "待审规格与商品现有规格冲突，请驳回让商家修改")
							return nil
						}
					}
					// 旧待审版本的品牌、副标题、详情与属性为 NULL，通过时保持线上值。
					if _, err := tx.ExecContext(ctx, `UPDATE spu p JOIN spu_draft d ON d.spu_id=p.id
SET p.title=d.title, p.category_id=d.category_id, p.main_image=JSON_UNQUOTE(JSON_EXTRACT(d.images, '$[0]')), p.brand=COALESCE(d.brand, p.brand),
p.subtitle=COALESCE(d.subtitle, p.subtitle), p.reject_reason='', p.last_reviewed_revision_at=d.submitted_at,
p.version=p.version+1, p.updated_at=UTC_TIMESTAMP(3) WHERE p.id=?`, id); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `UPDATE spu_detail sd JOIN spu_draft d ON d.spu_id=sd.spu_id SET sd.images=d.images,
sd.description=COALESCE(d.description, sd.description), sd.attributes=COALESCE(d.attributes, sd.attributes), sd.spec_dims=COALESCE(d.spec_dims, sd.spec_dims)
WHERE sd.spu_id=?`, id); err != nil {
						return err
					}
				} else if _, err := tx.ExecContext(ctx, `UPDATE spu SET reject_reason=?, last_reviewed_revision_at=?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, reason, submitted, id); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM spu_draft WHERE spu_id=?`, id); err != nil {
					return err
				}
			}
			result = &product.BatchItem{Id: id, Ok: true}
			return s.productEvent(ctx, tx, "audit_decided", map[string]any{
				"spu_id": idStr(id), "shop_id": idStr(shopID), "approved": req.GetApprove(), "reason": reason, "revision": revision,
			})
		})
		if err != nil {
			return nil, fmt.Errorf("product: 审核商品: %w", err)
		}
		results = append(results, result)
	}
	return &product.BatchResults{Results: results}, nil
}

// applyDraftSpecs 审核通过时按待审规格维度改写现存规格：待审版本里的规格换成待审取值，其余（待审期间按线上维度新增的）保持原取值，
// 全部按待审维度重算组合指纹。有规格不符合待审维度或组合重复时返回 false 且不写库，由审核员驳回让商家修改。
// 待审版本生成后被删除的规格不在现存规格中，不会恢复。
func applyDraftSpecs(ctx context.Context, tx *sql.Tx, spuID int64, draftDims, skuSpecs []byte) (bool, error) {
	var dims []*product.SpecDim
	pending := map[int64]map[string]string{}
	if err := errors.Join(json.Unmarshal(draftDims, &dims), json.Unmarshal(skuSpecs, &pending)); err != nil {
		return false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id, spec FROM sku WHERE spu_id=? AND status='active' FOR UPDATE`, spuID)
	if err != nil {
		return false, err
	}
	ids, newSpecs, newDigests, used := []int64{}, [][]byte{}, []string{}, map[string]bool{}
	ok := true
	for rows.Next() {
		var skuID int64
		var raw []byte
		if err := rows.Scan(&skuID, &raw); err != nil {
			rows.Close()
			return false, err
		}
		spec, found := pending[skuID]
		if !found {
			if err := json.Unmarshal(raw, &spec); err != nil {
				rows.Close()
				return false, err
			}
		}
		digest, complete := specDigest(dims, spec)
		ok = ok && complete && !used[digest]
		used[digest] = true
		b, err := json.Marshal(spec)
		if err != nil {
			rows.Close()
			return false, err
		}
		ids, newSpecs, newDigests = append(ids, skuID), append(newSpecs, b), append(newDigests, digest)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil || !ok {
		return false, err
	}
	// 先把指纹改成临时值，规格互换取值时不会撞唯一索引。
	if _, err := tx.ExecContext(ctx, `UPDATE sku SET spec_digest=CONCAT('tmp:', id) WHERE spu_id=? AND status='active'`, spuID); err != nil {
		return false, err
	}
	for i, skuID := range ids {
		if _, err := tx.ExecContext(ctx, `UPDATE sku SET spec=?, spec_digest=? WHERE id=?`, newSpecs[i], newDigests[i], skuID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// changeStatus 运营强制下架 / 恢复：条件为当前状态 from，原因必填。
func (s *Service) changeStatus(ctx context.Context, req *product.TakedownReq, from, to string) (*product.ProductStatus, error) {
	reason := strings.TrimSpace(req.GetReason())
	if reason == "" || utf8.RuneCountInString(reason) > 200 {
		return nil, errs.InvalidField("reason", "原因为 1–200 字")
	}
	err := s.writeTx(ctx, func(tx *sql.Tx) error {
		var shopID int64
		var status string
		err := tx.QueryRowContext(ctx, `SELECT shop_id, status FROM spu WHERE id=? FOR UPDATE`, req.GetSpuId()).Scan(&shopID, &status)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if status != from {
			return errs.Conflict(status)
		}
		stored := ""
		if to == "taken_down" {
			stored = reason
		}
		if _, err := tx.ExecContext(ctx, `UPDATE spu SET status=?, reject_reason=?, version=version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, to, stored, req.GetSpuId()); err != nil {
			return err
		}
		if to != "taken_down" {
			return nil
		}
		return s.productEvent(ctx, tx, "takedown", map[string]any{"spu_id": idStr(req.GetSpuId()), "shop_id": idStr(shopID), "reason": reason})
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("product: 修改商品状态: %w", err)
	}
	return &product.ProductStatus{SpuId: req.GetSpuId(), Status: to}, nil
}

func (s *Service) TakedownProduct(ctx context.Context, req *product.TakedownReq) (*product.ProductStatus, error) {
	return s.changeStatus(ctx, req, "on_sale", "taken_down")
}

func (s *Service) RestoreProduct(ctx context.Context, req *product.TakedownReq) (*product.ProductStatus, error) {
	return s.changeStatus(ctx, req, "taken_down", "on_sale")
}
