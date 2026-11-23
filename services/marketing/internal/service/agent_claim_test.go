package service

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func agentClaimRequest(t *testing.T, s *Service, uid, proposal int64, ids ...int64) *marketing.AgentClaimReq {
	t.Helper()
	preview, err := s.PreviewAgentClaim(t.Context(), &marketing.PreviewAgentClaimReq{UserId: uid, TemplateIds: ids})
	if err != nil || len(preview.GetLines()) != len(ids) {
		t.Fatalf("预览：%+v %v", preview, err)
	}
	req := &marketing.AgentClaimReq{Ref: &marketing.AgentClaimRef{UserId: uid, ProposalId: proposal}, Fingerprint: strings.Repeat("a", 64)}
	for _, line := range preview.GetLines() {
		req.Lines = append(req.Lines, &marketing.AgentClaimLine{TemplateId: line.GetTemplate().GetId(), ExpectedMine: line.GetMine(), TemplateFingerprint: line.GetTemplateFingerprint()})
	}
	return req
}

func TestAgentClaimTemplateFingerprint(t *testing.T) {
	in := &marketing.TemplateInput{Issuer: "shop", ShopId: 10, ProductIds: []int64{100, 101}, Type: "discount", Value: 900, ThresholdCents: 5000, ValidFromMs: 100, ValidToMs: 200, Total: 10, PerUserLimit: 2}
	tpl := &marketing.Template{Id: 7, Input: in, Status: "active", Claimed: 0}
	before, err := agentClaimTemplateFingerprint(tpl)
	if err != nil || !validClaimDigest(before) {
		t.Fatalf("模板指纹：%q %v", before, err)
	}
	tpl.Claimed++
	after, err := agentClaimTemplateFingerprint(tpl)
	if err != nil || before != after {
		t.Fatalf("全局余量仍足时模板指纹不应变化：%s %v", after, err)
	}
	for name, mutate := range map[string]func(*marketing.Template){
		"范围":   func(x *marketing.Template) { x.Input.ProductIds = []int64{101} },
		"有效期":  func(x *marketing.Template) { x.Input.ValidToMs++ },
		"活动状态": func(x *marketing.Template) { x.Status = "ended" },
		"折扣":   func(x *marketing.Template) { x.Input.Value++ },
		"门槛":   func(x *marketing.Template) { x.Input.ThresholdCents++ },
		"限领":   func(x *marketing.Template) { x.Input.PerUserLimit++ },
		"发放量":  func(x *marketing.Template) { x.Input.Total++ },
		"店铺":   func(x *marketing.Template) { x.Input.ShopId++ },
	} {
		t.Run(name, func(t *testing.T) {
			clone, input := *tpl, *in
			clone.Input = &input
			mutate(&clone)
			got, err := agentClaimTemplateFingerprint(&clone)
			if err != nil || before == got {
				t.Fatalf("事实变化未更新指纹：%s %v", got, err)
			}
		})
	}
}

func TestAgentClaimAtomicReceipt(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	a, b := f.template(t, 10, 3), f.template(t, 10, 2)
	// 先有普通领券，预览携带真实 mine；其他用户领取但仍有余量，整批仍可执行。
	if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: a, IdempotencyKey: new("ordinary")}); err != nil {
		t.Fatal(err)
	}
	req := agentClaimRequest(t, f.s, 7, 11, b, a)
	if req.Lines[0].GetTemplateId() != a || req.Lines[0].GetExpectedMine() != 1 || req.Lines[1].GetExpectedMine() != 0 {
		t.Fatalf("预览未按模板排序或领取计数错误：%+v", req.Lines)
	}
	if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 8, TemplateId: b}); err != nil {
		t.Fatal(err)
	}
	if out, err := f.s.GetAgentClaimReceipt(ctx, req.GetRef()); err != nil || out.GetStatus() != "not_found" || out.GetFingerprint() != "" {
		t.Fatalf("初始回执：%+v %v", out, err)
	}
	// 执行输入顺序不影响锁顺序和回执。
	slices.Reverse(req.Lines)
	out, err := f.s.ExecuteAgentClaim(ctx, req)
	if err != nil || out.GetStatus() != "executed" || len(out.GetCouponIds()) != 2 || out.GetFingerprint() != req.GetFingerprint() {
		t.Fatalf("执行回执：%+v %v", out, err)
	}
	for i, tpl := range []int64{a, b} {
		var gotTemplate, uid int64
		if err := f.s.db.QueryRowContext(ctx, "SELECT template_id,user_id FROM user_coupon WHERE id=?", out.GetCouponIds()[i]).Scan(&gotTemplate, &uid); err != nil || gotTemplate != tpl || uid != 7 {
			t.Fatalf("实际领取与回执不符：%d %d %v", gotTemplate, uid, err)
		}
	}
	slices.Reverse(req.Lines)
	again, err := f.s.ExecuteAgentClaim(ctx, req)
	if err != nil || !slices.Equal(again.GetCouponIds(), out.GetCouponIds()) {
		t.Fatalf("执行重放：%+v %v", again, err)
	}
	saved, err := f.s.GetAgentClaimReceipt(ctx, req.GetRef())
	if err != nil || saved.GetFingerprint() != req.GetFingerprint() || !slices.Equal(saved.GetCouponIds(), out.GetCouponIds()) {
		t.Fatalf("查单：%+v %v", saved, err)
	}
	foreign, err := f.s.GetAgentClaimReceipt(ctx, &marketing.AgentClaimRef{UserId: 8, ProposalId: 11})
	if err != nil || foreign.GetStatus() != "not_found" {
		t.Fatalf("跨用户回执：%+v %v", foreign, err)
	}
	req.Lines[0].ExpectedMine++
	if _, err := f.s.ExecuteAgentClaim(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("同指纹篡改执行行：%v", err)
	}
	req.Lines[0].ExpectedMine--
	req.Fingerprint = strings.Repeat("b", 64)
	if _, err := f.s.ExecuteAgentClaim(ctx, req); !errs.Is(err, errs.IdempotencyReused) {
		t.Fatalf("提案指纹冲突：%v", err)
	}
	assertStatusCount(t, f, 7, "unused", 3)
}

func TestAgentClaimStaleWholeBatch(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.s.GetProduct = func(_ context.Context, r *product.GetReq) (*product.ProductDetail, error) {
		return &product.ProductDetail{Id: r.GetId(), Shop: &product.ShopBrief{Id: 10}}, nil
	}
	for i, cases := range []struct {
		name   string
		change func(t *testing.T, tpl int64)
	}{
		{"范围变更", func(t *testing.T, tpl int64) {
			if _, err := f.s.db.ExecContext(ctx, "UPDATE coupon_template SET scope=JSON_ARRAY(101) WHERE id=?", tpl); err != nil {
				t.Fatal(err)
			}
		}},
		{"停止发放", func(t *testing.T, tpl int64) {
			if _, err := f.s.StopShopTemplate(ctx, &marketing.ShopTemplateRef{ShopId: 10, Id: tpl}); err != nil {
				t.Fatal(err)
			}
		}},
		{"有效期变更", func(t *testing.T, tpl int64) {
			if _, err := f.s.db.ExecContext(ctx, "UPDATE coupon_template SET valid_to=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND WHERE id=?", tpl); err != nil {
				t.Fatal(err)
			}
		}},
		{"已达库存", func(t *testing.T, tpl int64) {
			for _, uid := range []int64{8, 9} {
				if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: uid, TemplateId: tpl}); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"用户领券事实变化", func(t *testing.T, tpl int64) {
			if _, err := f.s.Claim(ctx, &marketing.ClaimReq{UserId: 7, TemplateId: tpl}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(cases.name, func(t *testing.T) {
			first := f.template(t, 10, 2)
			now := time.Now().UTC()
			row, err := f.s.CreateShopTemplate(ctx, &marketing.TemplateInput{Issuer: "shop", ShopId: 10, Type: "full_reduction", Value: 100, Total: 2, PerUserLimit: 2,
				ValidFromMs: now.Add(-time.Hour).UnixMilli(), ValidToMs: now.Add(time.Hour).UnixMilli(), CampaignTitle: new("指定商品券"),
				OperationId: new(fmt.Sprintf("%032x", i+1)), ProductIds: []int64{100}})
			if err != nil {
				t.Fatal(err)
			}
			second := row.GetTemplate().GetId()
			req := agentClaimRequest(t, f.s, 7, int64(i+100), first, second)
			cases.change(t, second)
			out, err := f.s.ExecuteAgentClaim(ctx, req)
			if err != nil || out.GetStatus() != "stale" || len(out.GetCouponIds()) != 0 {
				t.Fatalf("整批应为 stale：%+v %v", out, err)
			}
			saved, err := f.s.GetAgentClaimReceipt(ctx, req.GetRef())
			if err != nil || saved.GetStatus() != "stale" || saved.GetFingerprint() != req.GetFingerprint() {
				t.Fatalf("stale 回执：%+v %v", saved, err)
			}
			unchanged, err := f.s.GetTemplate(ctx, &marketing.ByIdReq{Id: first})
			if err != nil || unchanged.GetClaimed() != 0 {
				t.Fatalf("前一张券被部分领取：%+v %v", unchanged, err)
			}
			again, err := f.s.ExecuteAgentClaim(ctx, req)
			if err != nil || again.GetStatus() != "stale" {
				t.Fatalf("stale 重放：%+v %v", again, err)
			}
		})
	}
}

func TestAgentClaimConcurrentReceiptAndQuota(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	a, b := f.template(t, 10, 2), f.template(t, 10, 2)
	req := agentClaimRequest(t, f.s, 7, 1, a, b)
	const workers = 6
	var wg sync.WaitGroup
	receipts := make(chan *marketing.AgentClaimReceipt, workers)
	for range workers {
		wg.Go(func() {
			out, err := f.s.ExecuteAgentClaim(ctx, req)
			if err != nil {
				t.Errorf("同提案并发执行：%v", err)
				return
			}
			receipts <- out
		})
	}
	wg.Wait()
	close(receipts)
	var first []int64
	for out := range receipts {
		if out.GetStatus() != "executed" || len(out.GetCouponIds()) != 2 {
			t.Fatalf("同提案并发回执：%+v", out)
		}
		if first == nil {
			first = out.GetCouponIds()
		}
		if !slices.Equal(first, out.GetCouponIds()) {
			t.Fatalf("同提案重复发券：%v / %v", first, out.GetCouponIds())
		}
	}
	assertStatusCount(t, f, 7, "unused", 2)

	// 普通 Claim 与助手批领共用模板行锁，最后一张只发一次，另一个模板不能局部发券。
	last := f.template(t, 1, 1)
	other := f.template(t, 10, 2)
	raceReq := agentClaimRequest(t, f.s, 7, 2, last, other)
	var agent *marketing.AgentClaimReceipt
	var agentErr, ordinaryErr error
	wg.Go(func() { agent, agentErr = f.s.ExecuteAgentClaim(ctx, raceReq) })
	wg.Go(func() { _, ordinaryErr = f.s.Claim(ctx, &marketing.ClaimReq{UserId: 8, TemplateId: last}) })
	wg.Wait()
	if agentErr != nil {
		t.Fatal(agentErr)
	}
	lastRow, err := f.s.GetTemplate(ctx, &marketing.ByIdReq{Id: last})
	if err != nil || lastRow.GetClaimed() != 1 {
		t.Fatalf("最后一张超领：%+v %v", lastRow, err)
	}
	otherRow, err := f.s.GetTemplate(ctx, &marketing.ByIdReq{Id: other})
	if err != nil {
		t.Fatal(err)
	}
	switch agent.GetStatus() {
	case "executed":
		if ordinaryErr == nil || otherRow.GetClaimed() != 1 {
			t.Fatalf("助手成功后普通领券或整批计数异常：%v %+v", ordinaryErr, otherRow)
		}
	case "stale":
		if ordinaryErr != nil || otherRow.GetClaimed() != 0 {
			t.Fatalf("助手 stale 后局部发券：%v %+v", ordinaryErr, otherRow)
		}
	default:
		t.Fatalf("未知回执：%+v", agent)
	}
}

func TestAgentClaimRollbackAfterPartialWrite(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	a, b := f.template(t, 10, 2), f.template(t, 10, 2)
	req := agentClaimRequest(t, f.s, 7, 1, a, b)
	// 第二个模板发券触发 SQL 失败，第一张券及其领取计数、回执必须一同回滚。
	if _, err := f.s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TRIGGER reject_second_claim BEFORE INSERT ON user_coupon FOR EACH ROW
BEGIN IF NEW.template_id = %d THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test only'; END IF; END`, b)); err != nil {
		t.Fatal(err)
	}
	if out, err := f.s.ExecuteAgentClaim(ctx, req); err != nil || out.GetStatus() != "failed" {
		t.Fatalf("确定回滚须保留失败回执：%+v %v", out, err)
	}
	assertStatusCount(t, f, 7, "unused", 0)
	for _, id := range []int64{a, b} {
		tpl, err := f.s.GetTemplate(ctx, &marketing.ByIdReq{Id: id})
		if err != nil || tpl.GetClaimed() != 0 {
			t.Fatalf("模板计数未回滚：%+v %v", tpl, err)
		}
	}
	if out, err := f.s.GetAgentClaimReceipt(ctx, req.GetRef()); err != nil || out.GetStatus() != "failed" {
		t.Fatalf("失败事务无确定回执：%+v %v", out, err)
	}
	if _, err := f.s.db.ExecContext(ctx, "DROP TRIGGER reject_second_claim"); err != nil {
		t.Fatal(err)
	}
	if out, err := f.s.ExecuteAgentClaim(ctx, req); err != nil || out.GetStatus() != "failed" || len(out.GetCouponIds()) != 0 {
		t.Fatalf("恢复后原请求不得重新领券：%+v %v", out, err)
	}
	// 新预览与用户的新确认可以再次领取。
	fresh := agentClaimRequest(t, f.s, 7, 2, a, b)
	if out, err := f.s.ExecuteAgentClaim(ctx, fresh); err != nil || out.GetStatus() != "executed" || len(out.GetCouponIds()) != 2 {
		t.Fatalf("新提案领取：%+v %v", out, err)
	}
}
