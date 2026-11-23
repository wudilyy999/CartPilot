package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/mq"
)

func TestSearchChangesProductLifecycle(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	watermark := func() int64 {
		t.Helper()
		w, err := s.GetSearchWatermark(ctx, &product.Empty{})
		if err != nil {
			t.Fatal(err)
		}
		return w.Seq
	}
	cursor := watermark()
	changes := func() map[int64]*product.SearchDocument {
		t.Helper()
		page, err := s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: cursor, ThroughSeq: watermark()})
		if err != nil {
			t.Fatal(err)
		}
		cursor = page.NextSeq
		out := map[int64]*product.SearchDocument{}
		for _, item := range page.Items {
			if _, exists := out[item.SpuId]; exists {
				t.Fatalf("重复投影 %d", item.SpuId)
			}
			out[item.SpuId] = item.Document
		}
		return out
	}
	assertHidden := func(id int64) {
		t.Helper()
		docs := changes()
		if doc, exists := docs[id]; !exists || doc != nil {
			t.Fatalf("商品 %d 应生成删除投影: %+v", id, docs)
		}
	}
	assertVisible := func(id int64, title string, price int64) {
		t.Helper()
		doc := changes()[id]
		if doc == nil || doc.Title != title || doc.PriceCents != price {
			t.Fatalf("商品 %d 投影错误: %+v", id, doc)
		}
	}
	created, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Input: draftInput()})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Id
	assertHidden(id)
	submitted, err := s.SubmitProduct(ctx, &product.SubmitProductReq{ShopId: 10, Id: id, Version: created.Version})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{id}, Approve: true, Versions: map[int64]int64{id: submitted.Version}})
	if err != nil || !approved.Results[0].Ok {
		t.Fatalf("新商品审核 %v %v", approved, err)
	}
	assertHidden(id)
	shelve := func(onSale bool) {
		t.Helper()
		result, err := s.BatchShelve(ctx, &product.BatchShelveReq{ShopId: 10, SpuIds: []int64{id}, OnSale: onSale, InStockSpuIds: []int64{id}})
		if err != nil || !result.Results[0].Ok {
			t.Fatalf("上下架 %v %v", result, err)
		}
	}
	shelve(true)
	assertVisible(id, "新款耳机", 19900)
	current, err := s.GetProductEdit(ctx, &product.ShopProductReq{ShopId: 10, Id: id})
	if err != nil {
		t.Fatal(err)
	}
	current.Input.Title = "审核后标题"
	current.Input.Skus[0].PriceCents = 18900
	pending, err := s.SaveProduct(ctx, &product.SaveProductReq{ShopId: 10, Id: &id, Version: current.Version, Input: current.Input})
	if err != nil || pending.PendingReview == nil {
		t.Fatalf("提交修改稿 %v %v", pending, err)
	}
	assertVisible(id, "新款耳机", 18900)
	approved, err = s.AuditProducts(ctx, &product.AuditProductsReq{SpuIds: []int64{id}, Approve: true, Versions: map[int64]int64{id: pending.Version}, RevisionSubmittedAtMs: map[int64]int64{id: pending.PendingReview.SubmittedAtMs}})
	if err != nil || !approved.Results[0].Ok {
		t.Fatalf("修改稿审核 %v %v", approved, err)
	}
	assertVisible(id, "审核后标题", 18900)
	price, err := s.BatchPrice(ctx, &product.BatchPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: current.Input.Skus[0].GetId(), PriceCents: 17900}}})
	if err != nil || !price.Results[0].Ok {
		t.Fatalf("改价 %v %v", price, err)
	}
	assertVisible(id, "审核后标题", 17900)
	// 同店全部在售商品一并删除；旧版解冻事件不会生成错误的公开投影。
	shopEvent := func(kind string, version int) {
		t.Helper()
		data := fmt.Sprintf(`{"shop_id":"10","owner_id":"1","shop_name":"声学工坊","state_version":%d}`, version)
		if err := s.HandleEvent(ctx, mq.Envelope{EventType: kind, Data: json.RawMessage(data)}); err != nil {
			t.Fatal(err)
		}
	}
	shopEvent("merchant.frozen", 3)
	shopEvent("merchant.unfrozen", 2)
	frozen := changes()
	for _, spu := range []int64{100, 101, id} {
		if doc, exists := frozen[spu]; !exists || doc != nil {
			t.Fatalf("冻结投影 %d: %v", spu, frozen)
		}
	}
	shopEvent("merchant.unfrozen", 4)
	assertVisible(id, "审核后标题", 17900)
	shelve(false)
	assertHidden(id)
	shelve(true)
	assertVisible(id, "审核后标题", 17900)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM spu WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	assertHidden(id)
}

func TestSearchChangesCommitOrderAndReplay(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	before, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE spu SET title='先提交' WHERE id=100`); err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		_, err := s.db.ExecContext(ctx, `UPDATE spu SET title='后提交' WHERE id=101`)
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("后事务绕过未提交水位锁: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	whileOpen, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil || whileOpen.Seq != before.Seq {
		t.Fatalf("未提交日志被暴露: %v %v", whileOpen, err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	after, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	// 同一请求在后续下架提交后重放，必须返回删除而非旧标题。
	req := &product.SearchChangesReq{AfterSeq: before.Seq, ThroughSeq: after.Seq}
	page, err := s.ListSearchChanges(ctx, req)
	if err != nil || page.NextSeq != after.Seq || len(page.Items) != 2 || page.Items[0].SpuId != 100 || page.Items[1].SpuId != 101 {
		t.Fatalf("提交顺序: %v %v", page, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE spu SET status='in_warehouse' WHERE id=100`); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListSearchChanges(ctx, req)
	if err != nil || page.Items[0].Document != nil || page.Items[1].Document.Title != "后提交" {
		t.Fatalf("重放未读取最新投影: %v %v", page, err)
	}
	rollback, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rollback.ExecContext(ctx, `UPDATE spu SET title='回滚' WHERE id=101`); err != nil {
		rollback.Rollback()
		t.Fatal(err)
	}
	beforeRollback, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		rollback.Rollback()
		t.Fatal(err)
	}
	if err := rollback.Rollback(); err != nil {
		t.Fatal(err)
	}
	final, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil || final.Seq != beforeRollback.Seq {
		t.Fatalf("回滚不应留下日志: %v %v", final, err)
	}
}

// 用两个商品制造全局提交锁与 SPU 行锁的逆序，验证明确死锁回滚后整笔重试。
func TestSearchChangesConcurrentDeadlockRetry(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	firstLocked, secondLocked := make(chan struct{}), make(chan struct{})
	done := make(chan error, 2)
	var firstAttempts, secondAttempts int
	go func() {
		done <- s.writeTx(ctx, func(tx *sql.Tx) error {
			firstAttempts++
			if _, err := tx.ExecContext(ctx, `UPDATE spu SET sales_count=sales_count+1 WHERE id=100`); err != nil {
				return err
			}
			if firstAttempts == 1 {
				close(firstLocked)
				select {
				case <-secondLocked:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			_, err := tx.ExecContext(ctx, `UPDATE spu SET sales_count=sales_count+1 WHERE id=101`)
			return err
		})
	}()
	go func() {
		select {
		case <-firstLocked:
		case <-ctx.Done():
			done <- ctx.Err()
			return
		}
		done <- s.writeTx(ctx, func(tx *sql.Tx) error {
			secondAttempts++
			var id int64
			if err := tx.QueryRowContext(ctx, `SELECT id FROM spu WHERE id=101 FOR UPDATE`).Scan(&id); err != nil {
				return err
			}
			if secondAttempts == 1 {
				close(secondLocked)
			}
			_, err := tx.ExecContext(ctx, `UPDATE spu SET sales_count=sales_count+1 WHERE id=101`)
			return err
		})
	}()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if firstAttempts+secondAttempts < 3 {
		t.Fatal("未形成死锁重试")
	}
	var first, second int
	if err := s.db.QueryRowContext(ctx, `SELECT sales_count FROM spu WHERE id=100`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRowContext(ctx, `SELECT sales_count FROM spu WHERE id=101`).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if first != 1501 || second != 302 {
		t.Fatalf("死锁回滚/重试重复或丢失写入: %d %d", first, second)
	}
}

// 模拟保存商品先持有 SPU 锁、再写 SKU；改价并发进入时必须等 SPU 释放。
func TestSearchChangesConcurrentBatchPrice(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	before, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM spu WHERE id=100 FOR UPDATE`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		out, err := s.BatchPrice(ctx, &product.BatchPriceReq{ShopId: 10, Items: []*product.PriceItem{{SkuId: 1000, PriceCents: 78000}}})
		if err == nil && !out.Results[0].Ok {
			err = fmt.Errorf("改价失败: %v", out)
		}
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("改价绕过 SPU 锁: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sku SET price_cents=79000 WHERE id=1000`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	after, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	page, err := s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: before.Seq, ThroughSeq: after.Seq, Epoch: &before.Epoch})
	if err != nil || len(page.Items) != 1 || page.Items[0].Document.PriceCents != 78000 || s.outboxCount(t, "product.price_changed") != 1 {
		t.Fatalf("并发改价结果: %v %v", page, err)
	}
}

func TestSearchChangesRetentionAndEpoch(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	before, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil || before.Epoch == "" {
		t.Fatalf("初始水位: %v %v", before, err)
	}
	// 构造自增编号空洞以触发回收，无需写十万条测试记录。
	if _, err := s.db.ExecContext(ctx, `INSERT INTO search_change(seq,spu_id) VALUES (?,101)`, before.Seq+100001); err != nil {
		t.Fatal(err)
	}
	if err := s.TrimSearchChanges(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := s.GetSearchWatermark(ctx, &product.Empty{})
	if err != nil || after.FloorSeq != before.Seq || after.Seq != before.Seq+100001 {
		t.Fatalf("保留边界: %v %v", after, err)
	}
	gap, err := s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: 0, ThroughSeq: after.Seq, Epoch: &before.Epoch})
	if err != nil || len(gap.Items) != 0 || gap.Watermark.FloorSeq != before.Seq {
		t.Fatalf("未报告回收缺口: %v %v", gap, err)
	}
	page, err := s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: after.FloorSeq, ThroughSeq: after.Seq, Epoch: &before.Epoch})
	if err != nil || page.NextSeq != after.Seq || len(page.Items) != 1 || page.Items[0].SpuId != 101 {
		t.Fatalf("保留日志: %v %v", page, err)
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE search_change_lock SET epoch=UUID() WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	page, err = s.ListSearchChanges(ctx, &product.SearchChangesReq{AfterSeq: after.FloorSeq, ThroughSeq: after.Seq, Epoch: &before.Epoch})
	if err != nil || page.Watermark.Epoch == before.Epoch || len(page.Items) != 0 {
		t.Fatalf("未拒绝旧世代: %v %v", page, err)
	}
}
