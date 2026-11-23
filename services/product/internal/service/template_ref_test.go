package service

import (
	"context"
	"os"
	"testing"
	"time"

	product "github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// 运费模板只能被所属店铺的商品引用；引用计数包含所有引用该模板的商品，“被引用不可删”才不会漏算。
func TestShippingTemplateMustBelongToShop(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	in := draftInput()
	in.ShippingTemplateId = 77
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 20, Input: in}); err != nil {
		t.Fatalf("店铺 20 引用自己的模板 = %v", err)
	}
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: in}); fields(err)["shipping_template_id"] != "运费模板不存在或已删除" {
		t.Errorf("店铺 10 引用店铺 20 的模板 = %v", err)
	}
	own, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	own.Input.ShippingTemplateId = 77
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(own.GetId()), Version: own.GetVersion(), Input: own.Input}); fields(err)["shipping_template_id"] != "运费模板不存在或已删除" {
		t.Errorf("店铺 10 的已有商品改用店铺 20 的模板 = %v", err)
	}
	var refs int32
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM spu WHERE shipping_template_id=77`).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	usage, err := s.CountTemplateUsage(ctx, &product.TemplateUsageReq{ShopId: 20, TemplateIds: []int64{77}})
	if err != nil || usage.GetUsedBy()[77] != refs {
		t.Errorf("模板 77 引用数 = %+v, %v；库里实际引用 %d 件", usage, err, refs)
	}
}

// 删除模板前退役：被引用返回 TEMPLATE_IN_USE（含其他店铺的旧引用），他店模板返回 NOT_FOUND，退役后不能再被引用，重复退役直接成功。
func TestRetireShippingTemplate(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	created, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	retire := func(shopID, id int64) error {
		_, err := s.RetireShippingTemplate(ctx, &product.TemplateReq{ShopId: shopID, Id: id})
		return err
	}
	if err := retire(20, 9); !errs.Is(err, errs.NotFound) {
		t.Errorf("退役他店模板 = %v", err)
	}
	err = retire(10, 9)
	if e, ok := errs.As(err); !ok || e.Code != "TEMPLATE_IN_USE" || e.Status != 409 || e.Message != "有 1 件商品正在使用这个模板，不能删除" || e.Details["used_by"] != int64(1) {
		t.Fatalf("退役被引用的模板 = %v", err)
	}
	// 修复前跨店引用的旧数据：模板 9 登记在店铺 10 名下，店铺 20 的商品也引用了它，同样挡住删除。
	created.Input.ShippingTemplateId = 8
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: ptr(created.GetId()), Version: created.GetVersion(), Input: created.Input}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE spu SET shipping_template_id=9 WHERE id=102`); err != nil {
		t.Fatal(err)
	}
	if err := retire(10, 9); !hasCode(err, "TEMPLATE_IN_USE") {
		t.Errorf("退役被他店旧数据引用的模板 = %v", err)
	}
	if _, err := s.db.Exec(`UPDATE spu SET shipping_template_id=0 WHERE id=102`); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if err := retire(10, 9); err != nil {
			t.Fatalf("第 %d 次退役 = %v", i+1, err)
		}
	}
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()}); fields(err)["shipping_template_id"] != "运费模板不存在或已删除" {
		t.Errorf("引用已退役的模板 = %v", err)
	}
	// 从未被引用的模板也能退役，退役时登记归属，之后他店不能引用。
	if err := retire(20, 66); err != nil {
		t.Fatal(err)
	}
	in := draftInput()
	in.ShippingTemplateId = 66
	if _, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 20, Input: in}); fields(err)["shipping_template_id"] != "运费模板不存在或已删除" {
		t.Errorf("引用退役的未使用模板 = %v", err)
	}
}

// 保存与退役并发：保存已锁定模板时，退役等保存提交后再统计引用，返回 TEMPLATE_IN_USE；
// 退役已锁定模板时，保存等退役提交后读到已退役并被拒绝。两个方向都不会出现“统计时没有引用、删除后又被引用”。
func TestRetireShippingTemplateRacingSave(t *testing.T) {
	s := newService(t)
	ctx := context.Background()
	if _, err := s.db.Exec(`INSERT INTO shipping_template_ref (id, shop_id) VALUES (9, 10)`); err != nil {
		t.Fatal(err)
	}
	blocked := func(done chan error) {
		t.Helper()
		select {
		case err := <-done:
			t.Fatalf("应等待对方事务提交，却直接返回 %v", err)
		case <-time.After(500 * time.Millisecond):
		}
	}

	// 保存在先：与 SaveProduct 相同的加锁步骤，商品引用尚未提交。
	saver, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := useShippingTemplate(ctx, saver, 10, 9); err != nil {
		t.Fatal(err)
	}
	if _, err := saver.Exec(`UPDATE spu SET shipping_template_id=9 WHERE id=101`); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.RetireShippingTemplate(ctx, &product.TemplateReq{ShopId: 10, Id: 9})
		done <- err
	}()
	blocked(done)
	if err := saver.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !hasCode(err, "TEMPLATE_IN_USE") {
		t.Fatalf("保存提交后的退役 = %v", err)
	}
	if _, err := s.db.Exec(`UPDATE spu SET shipping_template_id=0 WHERE id=101`); err != nil {
		t.Fatal(err)
	}

	// 退役在先：与 RetireShippingTemplate 相同的排他锁，退役尚未提交。
	retirer, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := retirer.Exec(`SELECT shop_id FROM shipping_template_ref WHERE id=9 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	go func() {
		_, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
		done <- err
	}()
	blocked(done)
	if _, err := retirer.Exec(`UPDATE shipping_template_ref SET retired_at=UTC_TIMESTAMP(3) WHERE id=9`); err != nil {
		t.Fatal(err)
	}
	if err := retirer.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; fields(err)["shipping_template_id"] != "运费模板不存在或已删除" {
		t.Fatalf("退役提交后的保存 = %v", err)
	}
	var refs int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM spu WHERE shipping_template_id=9`).Scan(&refs); err != nil || refs != 0 {
		t.Fatalf("退役后仍有 %d 件商品引用, %v", refs, err)
	}
}

// 迁移 0005 的 down 与 up 可以往返执行，up 回填已有引用。
func TestShippingTemplateRefMigrationDown(t *testing.T) {
	s := newService(t)
	if _, err := s.db.Exec(`UPDATE spu SET shipping_template_id=5 WHERE id IN (100, 101)`); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"0005_shipping_template_ref.down.sql", "0005_shipping_template_ref.up.sql"} {
		b, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(string(b)); err != nil {
			t.Fatalf("执行 %s: %v", file, err)
		}
	}
	var shopID int64
	if err := s.db.QueryRow(`SELECT shop_id FROM shipping_template_ref WHERE id=5`).Scan(&shopID); err != nil || shopID != 10 {
		t.Fatalf("回填 = %d, %v", shopID, err)
	}
}
