package service

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"
	"testing"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
)

// onlineContent 读取买家可见的品牌、副标题、详情、属性、规格维度与规格 1000 的取值。
func (s *Service) onlineContent(t *testing.T) string {
	t.Helper()
	var brand, subtitle, description, attrs, dims, spec string
	if err := s.db.QueryRow(`SELECT p.brand, p.subtitle, d.description, d.attributes, d.spec_dims, k.spec
FROM spu p JOIN spu_detail d ON d.spu_id=p.id JOIN sku k ON k.id=1000 WHERE p.id=100`).Scan(&brand, &subtitle, &description, &attrs, &dims, &spec); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprint(brand, "|", subtitle, "|", description, "|", attrs, "|", dims, "|", spec)
}

// 已审核商品修改副标题、品牌、详情、属性、规格名称或取值，都只写待审版本，线上保持审核过的内容（docs/platform/05 M-PROD-03）。
func TestReviewedContentFieldsGoToRevision(t *testing.T) {
	edits := []struct {
		name string
		edit func(in *product.ProductInput)
	}{
		{"副标题", func(in *product.ProductInput) { in.Subtitle = "未经审核的副标题" }},
		{"品牌", func(in *product.ProductInput) { in.Brand = "未经审核的品牌" }},
		{"详情", func(in *product.ProductInput) { in.Description = "未经审核的详情" }},
		{"属性", func(in *product.ProductInput) { in.Attributes["材质"] = "镁合金" }},
		{"规格取值", func(in *product.ProductInput) {
			in.SpecDims[0].Values = []string{"曜石黑", "白"}
			in.Skus[0].Spec = map[string]string{"颜色": "曜石黑"}
		}},
		{"规格名称", func(in *product.ProductInput) {
			in.SpecDims[0].Name = "配色"
			for _, sk := range in.Skus {
				sk.Spec = map[string]string{"配色": sk.Spec["颜色"]}
			}
		}},
	}
	for _, c := range edits {
		t.Run(c.name, func(t *testing.T) {
			s := newService(t)
			ctx := context.Background()
			before := s.onlineContent(t)
			e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
			if err != nil || e.GetStatus() != "on_sale" {
				t.Fatalf("编辑数据 = %+v, %v", e, err)
			}
			e.Input.ShippingTemplateId = 9
			c.edit(e.Input)
			saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: e.Input})
			if err != nil || saved.PendingReview == nil || s.outboxCount(t, "product.audit_requested") != 1 {
				t.Errorf("应生成待审版本 = %+v, %v", saved.GetPendingReview(), err)
			}
			if after := s.onlineContent(t); after != before {
				t.Errorf("线上内容未经审核就变了：\n修改前 %s\n修改后 %s", before, after)
			}
		})
	}
}

// approveRevision 按当前待审版本的提交时间审核通过商品 100，返回该条结果。
func (s *Service) approveRevision(t *testing.T, e *product.ProductEdit) *product.BatchItem {
	t.Helper()
	res, err := s.AuditProducts(context.Background(), &product.AuditProductsReq{SpuIds: []int64{100}, Approve: true,
		RevisionSubmittedAtMs: map[int64]int64{100: e.GetPendingReview().GetSubmittedAtMs()}})
	if err != nil {
		t.Fatal(err)
	}
	return res.GetResults()[0]
}

// 待审版本带上全部待审内容；价格立即生效；审核通过后标题、品牌、副标题、详情、属性、规格维度与规格取值整体上线，
// 规格组合指纹按新取值重算，未改的规格保持原取值。
func TestRevisionCarriesAndAppliesContent(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil {
		t.Fatal(err)
	}
	in := e.Input
	in.ShippingTemplateId = 9
	in.Title, in.Brand, in.Subtitle, in.Description = "降噪耳机 Pro 新版", "AURA Audio", "45dB 主动降噪", "更好的声音"
	in.Attributes = map[string]string{"颜色": "曜石黑", "材质": "镁合金"}
	in.SpecDims[0].Values = []string{"曜石黑", "白"}
	in.Skus[0].Spec = map[string]string{"颜色": "曜石黑"}
	in.Skus[0].PriceCents = 79900
	saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: in})
	if err != nil {
		t.Fatal(err)
	}
	d := saved.GetPendingReview()
	if d.GetTitle() != in.Title || d.GetBrand() != in.Brand || d.GetSubtitle() != in.Subtitle || d.GetDescription() != in.Description ||
		!maps.Equal(d.GetAttributes(), in.Attributes) || !reflect.DeepEqual(d.GetSpecDims(), in.SpecDims) ||
		!reflect.DeepEqual(d.GetSkuSpecs(), map[int64]map[string]string{1000: {"颜色": "曜石黑"}, 1001: {"颜色": "白"}}) {
		t.Fatalf("待审版本 = %+v", d)
	}
	online := saved.GetInput()
	if online.GetBrand() != "AURA" || online.GetSkus()[0].GetSpec()["颜色"] != "黑" || online.GetSkus()[0].GetPriceCents() != 79900 {
		t.Fatalf("线上版本 = %+v", online)
	}
	// 规格名称或取值待审时不能同时新增规格。
	in = saved.GetInput()
	in.ShippingTemplateId = 9
	in.SpecDims[0].Values = []string{"黑", "白", "银"}
	in.Skus = append(in.Skus, &product.SkuInput{Spec: map[string]string{"颜色": "银"}, PriceCents: 99900})
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: saved.GetVersion(), Input: in}); fields(err)["skus.2.spec"] != "规格名称或取值修改待审核，审核通过后再新增规格" {
		t.Fatalf("待审规格时新增规格 = %v", err)
	}
	if r := s.approveRevision(t, saved); !r.GetOk() {
		t.Fatalf("审核通过 = %+v", r)
	}
	after, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || after.PendingReview != nil {
		t.Fatalf("通过后 = %+v, %v", after, err)
	}
	got := after.GetInput()
	if got.GetTitle() != "降噪耳机 Pro 新版" || got.GetBrand() != "AURA Audio" || got.GetSubtitle() != "45dB 主动降噪" || got.GetDescription() != "更好的声音" ||
		!maps.Equal(got.GetAttributes(), map[string]string{"颜色": "曜石黑", "材质": "镁合金"}) || got.GetSpecDims()[0].GetValues()[0] != "曜石黑" ||
		got.GetSkus()[0].GetSpec()["颜色"] != "曜石黑" || got.GetSkus()[1].GetSpec()["颜色"] != "白" {
		t.Fatalf("通过后线上 = %+v", got)
	}
	want, _ := specDigest(got.GetSpecDims(), map[string]string{"颜色": "曜石黑"})
	var digest string
	if err := s.db.QueryRow(`SELECT spec_digest FROM sku WHERE id=1000`).Scan(&digest); err != nil || digest != want {
		t.Fatalf("规格指纹 = %s, %v", digest, err)
	}
}

// 规格待审期间按线上规格维度重新添加的规格不符合待审维度：审核通过返回 SPEC_CONFLICT，线上与待审版本都不变，可以驳回。
func TestRevisionSpecConflict(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil {
		t.Fatal(err)
	}
	in := e.Input
	in.ShippingTemplateId = 9
	in.SpecDims[0].Name = "配色"
	for _, sk := range in.Skus {
		sk.Spec = map[string]string{"配色": sk.Spec["颜色"]}
	}
	saved, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: e.GetVersion(), Input: in})
	if err != nil {
		t.Fatal(err)
	}
	// 线上内容不变，只删除白色规格并按线上维度重新添加：不改待审内容，立即生效。
	in = saved.GetInput()
	in.ShippingTemplateId = 9
	in.Skus = []*product.SkuInput{in.Skus[0], {Spec: map[string]string{"颜色": "白"}, PriceCents: 99900}}
	readded, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(int64(100)), Version: saved.GetVersion(), Input: in})
	if err != nil || readded.GetPendingReview().GetSubmittedAtMs() != saved.GetPendingReview().GetSubmittedAtMs() {
		t.Fatalf("重新添加规格 = %+v, %v", readded.GetPendingReview(), err)
	}
	before := s.onlineContent(t)
	if r := s.approveRevision(t, readded); r.GetOk() || r.GetCode() != "SPEC_CONFLICT" {
		t.Fatalf("规格冲突时审核通过 = %+v", r)
	}
	now, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	if err != nil || now.PendingReview == nil || s.onlineContent(t) != before || s.outboxCount(t, "product.audit_decided") != 0 {
		t.Fatalf("冲突后 = %+v, %v", now, err)
	}
	res, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{100}, Reason: ptr("规格名称不规范"),
		RevisionSubmittedAtMs: map[int64]int64{100: now.GetPendingReview().GetSubmittedAtMs()}})
	if err != nil || !res.GetResults()[0].GetOk() || s.onlineContent(t) != before {
		t.Fatalf("驳回 = %+v, %v", res, err)
	}
}

// 迁移 0006 之前生成的待审版本只有标题、类目与图片：读取时其余内容显示线上值，审核通过只替换标题、类目与图片。
func TestLegacyRevisionWithoutContent(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`INSERT INTO spu_draft (spu_id, title, category_id, images, submitted_at) VALUES (100, '旧待审标题', 2, '["img/old.jpg"]', UTC_TIMESTAMP(3))`); err != nil {
		t.Fatal(err)
	}
	before := s.onlineContent(t)
	e, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: 100})
	d := e.GetPendingReview()
	if err != nil || d.GetTitle() != "旧待审标题" || d.GetBrand() != "AURA" || d.GetDescription() != "好声音" || d.GetAttributes()["材质"] != "铝合金" ||
		d.GetSpecDims()[0].GetName() != "颜色" || len(d.GetSkuSpecs()) != 0 {
		t.Fatalf("旧待审版本 = %+v, %v", d, err)
	}
	if r := s.approveRevision(t, e); !r.GetOk() {
		t.Fatalf("审核通过 = %+v", r)
	}
	var title, image string
	if err := s.db.QueryRow(`SELECT title, main_image FROM spu WHERE id=100`).Scan(&title, &image); err != nil || title != "旧待审标题" || image != "img/old.jpg" ||
		s.onlineContent(t) != before {
		t.Fatalf("通过后 = %s %s %s, %v", title, image, s.onlineContent(t), err)
	}
}

// 迁移 0006 的 down 与 up 可以往返执行。
func TestSpuDraftContentMigrationDown(t *testing.T) {
	s := newService(t)
	for _, file := range []string{"0006_spu_draft_content.down.sql", "0006_spu_draft_content.up.sql"} {
		b, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(string(b)); err != nil {
			t.Fatalf("执行 %s: %v", file, err)
		}
	}
}
