package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	aftersale "github.com/Zesadv7/voyacart-agent/api/gen/aftersale"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

const (
	buyerID int64 = 7
	shopID  int64 = 5
)

// fakeRefunder 记录每个资金步骤的调用次数，可按步骤或按售后单注入失败。
type fakeRefunder struct {
	mu     sync.Mutex
	fail   map[string]error
	failAs map[string]error
	calls  map[string]int
	last   *aftersale.Aftersale
}

func (f *fakeRefunder) step(name string, a *aftersale.Aftersale) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[name]++
	f.last = a
	if err := f.failAs[a.GetAsNo()]; err != nil {
		return err
	}
	return f.fail[name]
}

func (f *fakeRefunder) FreezeMerchant(_ context.Context, a *aftersale.Aftersale) error {
	return f.step("freeze", a)
}
func (f *fakeRefunder) RefundBuyer(_ context.Context, a *aftersale.Aftersale) error {
	return f.step("refund", a)
}
func (f *fakeRefunder) PostRefund(_ context.Context, a *aftersale.Aftersale) error {
	return f.step("post", a)
}

func (f *fakeRefunder) count(name string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[name]
}

func (f *fakeRefunder) setFail(name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[name] = err
}

func (f *fakeRefunder) setFailAs(asNo string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAs[asNo] = err
}

// lockedBuffer 收集服务日志供断言；slog 处理器与测试读取可能并发。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fixture struct {
	s   *Service
	r   *fakeRefunder
	log *lockedBuffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRefunder{fail: map[string]error{}, failAs: map[string]error{}, calls: map[string]int{}}
	logs := &lockedBuffer{}
	svc := New(db, ids, r, slog.New(slog.NewJSONHandler(logs, nil)))
	svc.orderSchemaPrefix = ""
	if _, err := db.Exec(`CREATE TABLE shop_order_07(order_no VARCHAR(32) PRIMARY KEY,trade_no VARCHAR(32),buyer_id BIGINT,shop_id BIGINT,status VARCHAR(16),shipped_at DATETIME(3),pay_cents BIGINT,shipping_cents BIGINT);
 INSERT INTO shop_order_07 VALUES ('O1','T1',7,5,'paid',NULL,1000000,0),('O0','T1',7,5,'paid',NULL,1000000,0)`); err != nil {
		t.Fatal(err)
	}
	return &fixture{s: svc, r: r, log: logs}
}

// approveRefunding 商家同意且 Saga 中途失败：状态已提交，接口不报错，返回退款中详情。
func (f *fixture) approveRefunding(t *testing.T, asNo string) {
	t.Helper()
	got, err := f.s.Approve(context.Background(), &aftersale.ShopReq{AsNo: asNo, ShopId: shopID})
	if err != nil || got.GetStatus() != stRefunding {
		t.Fatalf("Saga 失败时同意 = %+v, %v", got, err)
	}
}

func createReq(asType string, item int64) *aftersale.CreateReq {
	return &aftersale.CreateReq{
		OrderNo: "O1", TradeNo: "T1", OrderItemId: item, BuyerId: buyerID, ShopId: shopID, ShopName: "旗舰店",
		Type: asType, Reason: "质量问题", Quantity: 1, AmountCents: 10000, MaxAmountCents: 10000,
		ApplyDeadlineAtMs: new(time.Now().Add(time.Hour).UnixMilli()),
		Line:              &aftersale.LineSnapshot{SkuId: 9, SpuId: 101, Title: "降噪耳机", SpecLabel: "黑", PriceCents: 12000, Quantity: 2, PayCents: 10000},
	}
}

func (f *fixture) create(t *testing.T, asType string, item int64) *aftersale.Aftersale {
	t.Helper()
	a, err := f.s.Create(context.Background(), createReq(asType, item))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func (f *fixture) status(t *testing.T, asNo string) string {
	t.Helper()
	a, err := f.s.GetForBuyer(context.Background(), &aftersale.BuyerReq{AsNo: asNo, BuyerId: buyerID})
	if err != nil {
		t.Fatal(err)
	}
	return a.GetStatus()
}

// events 统计某售后单的 vc_aftersale 事件标签序列（按写入顺序）。
func (f *fixture) events(t *testing.T, asNo string) []string {
	t.Helper()
	rows, err := f.s.db.Query(`SELECT tag, sharding_key, payload FROM outbox WHERE topic='vc_aftersale' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.as_no'))=? ORDER BY seq`, asNo)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	tags := []string{}
	for rows.Next() {
		var tag, key string
		var payload []byte
		if err := rows.Scan(&tag, &key, &payload); err != nil {
			t.Fatal(err)
		}
		var env struct {
			EventType string `json:"event_type"`
			Data      struct {
				OrderNo     string `json:"order_no"`
				OrderItemID string `json:"order_item_id"`
				ShopID      string `json:"shop_id"`
				BuyerID     string `json:"buyer_id"`
				AmountCents int64  `json:"amount_cents"`
			} `json:"data"`
		}
		if err := json.Unmarshal(payload, &env); err != nil {
			t.Fatal(err)
		}
		if key != "O1" || env.EventType != "aftersale."+tag || env.Data.OrderNo != "O1" || env.Data.ShopID != "5" || env.Data.BuyerID != "7" ||
			env.Data.OrderItemID == "" || env.Data.AmountCents != 10000 {
			t.Fatalf("事件内容不完整: %s %s", key, payload)
		}
		tags = append(tags, tag)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return tags
}

func ptr(v string) *string { return &v }

func isCode(err error, code string) bool {
	e, ok := errs.As(err)
	return ok && e.Code == code
}

// 仅退款：同意即走完三步 Saga；重复申请被拒；事件与状态迁移一一对应；协商记录完整。
func TestRefundOnlyFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	if a.GetStatus() != stRequested || a.GetTradeNo() != "T1" || a.GetLine().GetTitle() != "降噪耳机" || len(a.GetLogs()) != 1 || a.GetLogs()[0].GetAction() != "申请仅退款" {
		t.Fatalf("create = %+v", a)
	}
	if time.Until(time.UnixMilli(a.GetDeadlineAtMs())) < 47*time.Hour {
		t.Fatalf("商家处理时限应为 48 小时: %v", time.UnixMilli(a.GetDeadlineAtMs()))
	}
	if _, err := f.s.Create(ctx, createReq(typeRefundOnly, 100)); !isCode(err, "AFTERSALE_EXISTS") {
		t.Fatalf("进行中的售后应阻止重复申请: %v", err)
	}
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: 6}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("其他店铺同意 = %v, want NotFound", err)
	}
	got, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID})
	if err != nil || got.GetStatus() != stRefunded {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	if f.r.count("freeze") != 1 || f.r.count("refund") != 1 || f.r.count("post") != 1 || f.r.last.GetTradeNo() != "T1" {
		t.Fatalf("Saga 步骤调用 = %v", f.r.calls)
	}
	var sagaStatus string
	if err := f.s.db.QueryRow(`SELECT status FROM refund_saga WHERE as_no=?`, a.GetAsNo()).Scan(&sagaStatus); err != nil || sagaStatus != "done" {
		t.Fatalf("Saga 状态 = %s, %v", sagaStatus, err)
	}
	if tags := f.events(t, a.GetAsNo()); fmt.Sprint(tags) != "[opened approved refunded]" {
		t.Fatalf("事件序列 = %v", tags)
	}
	actions := []string{}
	for _, l := range got.GetLogs() {
		actions = append(actions, l.GetAction())
	}
	if fmt.Sprint(actions) != "[申请仅退款 商家同意退款 开始退款 退款成功]" {
		t.Fatalf("协商记录 = %v", actions)
	}
	// 重复同意：状态已结束返回冲突，不重复退款。
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID}); !errs.Is(err, errs.Conflict("")) || f.r.count("refund") != 1 {
		t.Fatalf("重复同意 = %v, refund=%d", err, f.r.count("refund"))
	}
	// 已全额退款的订单行即使网关上限还没扣减也不能再申请。
	if _, err := f.s.Create(ctx, createReq(typeRefundOnly, 100)); !isCode(err, "AMOUNT_EXCEEDED") {
		t.Fatalf("全额退款后再次申请: %v", err)
	}
}

// 退货退款：同意记录退货地址快照，买家运单落库，商家确认收货后退款；每一步都校验主体。
func TestReturnRefundFlow(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeReturn, 100)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("缺退货地址 = %v", err)
	}
	got, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("上海市 闵行区 申长路 988 号 售后中心")})
	if err != nil || got.GetStatus() != stReturning || got.GetReturnAddress() != "上海市 闵行区 申长路 988 号 售后中心" {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	if left := time.Until(time.UnixMilli(got.GetDeadlineAtMs())); left < 6*24*time.Hour || left > 7*24*time.Hour {
		t.Fatalf("寄回时限应为 7 天: %v", left)
	}
	ship := &aftersale.ReturnShipmentReq{AsNo: a.GetAsNo(), BuyerId: 8, Carrier: "顺丰速运", WaybillNo: "SF12345678"}
	if _, err := f.s.SubmitReturn(ctx, ship); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他人填运单 = %v", err)
	}
	ship.BuyerId = buyerID
	for _, bad := range []string{"SF123", "SF1234567890123456789", "SF-1234567"} {
		ship.WaybillNo = bad
		if _, err := f.s.SubmitReturn(ctx, ship); !isCode(err, "INVALID_ARGUMENT") {
			t.Fatalf("运单号 %s = %v", bad, err)
		}
	}
	ship.WaybillNo = "SF12345678"
	got, err = f.s.SubmitReturn(ctx, ship)
	if err != nil || got.GetStatus() != stReturned || got.GetReturnCarrier() != "顺丰速运" || got.GetReturnWaybillNo() != "SF12345678" {
		t.Fatalf("submit return = %+v, %v", got, err)
	}
	if _, err := f.s.ConfirmReturn(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: 6}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("其他店铺确认收货 = %v", err)
	}
	got, err = f.s.ConfirmReturn(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID})
	if err != nil || got.GetStatus() != stRefunded || f.r.count("refund") != 1 {
		t.Fatalf("confirm = %+v, %v, refund=%d", got, err, f.r.count("refund"))
	}
	if tags := f.events(t, a.GetAsNo()); fmt.Sprint(tags) != "[opened approved return_received refunded]" {
		t.Fatalf("事件序列 = %v", tags)
	}
}

// 查询与操作都按主体校验：买家只能看自己的，商家只能看本店的，不符一律 NotFound。
func TestOwnership(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeReturn, 100)
	if _, err := f.s.GetForBuyer(ctx, &aftersale.BuyerReq{AsNo: a.GetAsNo(), BuyerId: 8}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他人查看 = %v", err)
	}
	if _, err := f.s.GetForShop(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: 6}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他店查看 = %v", err)
	}
	if got, err := f.s.GetForShop(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID}); err != nil || len(got.GetLogs()) != 1 {
		t.Fatalf("本店查看 = %+v, %v", got, err)
	}
	if _, err := f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: a.GetAsNo(), BuyerId: 8}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他人撤销 = %v", err)
	}
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: 6, Reason: ptr("商品无问题")}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他店拒绝 = %v", err)
	}
	if _, err := f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: a.GetAsNo(), BuyerId: 8, Note: ptr("理由")}); !errors.Is(err, errs.NotFound) {
		t.Fatalf("他人申请介入 = %v", err)
	}
	if f.status(t, a.GetAsNo()) != stRequested {
		t.Fatal("越权操作不得改变状态")
	}
}

func TestCreateRequiresApplicationDeadline(t *testing.T) {
	s := &Service{}
	req := createReq(typeRefundOnly, 100)
	req.ApplyDeadlineAtMs = nil
	if _, err := s.Create(t.Context(), req); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("缺少申请期限应在写入前拒绝：%v", err)
	}
}

// 创建校验：金额不超过网关传入的上限，数量不超过订单行数量，类型与说明合法。
func TestCreateValidation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	cases := []struct {
		mutate func(*aftersale.CreateReq)
		code   string
	}{
		{func(r *aftersale.CreateReq) { r.AmountCents = 10001 }, "AMOUNT_EXCEEDED"},
		{func(r *aftersale.CreateReq) { r.AmountCents, r.MaxAmountCents = 100, 0 }, "AMOUNT_EXCEEDED"},
		{func(r *aftersale.CreateReq) { r.AmountCents = 0 }, "AMOUNT_EXCEEDED"},
		{func(r *aftersale.CreateReq) { r.Quantity = 3 }, "QUANTITY_EXCEEDED"},
		{func(r *aftersale.CreateReq) { r.Quantity = 0 }, "INVALID_ARGUMENT"},
		{func(r *aftersale.CreateReq) { r.Type = "exchange" }, "INVALID_ARGUMENT"},
		{func(r *aftersale.CreateReq) { r.Reason = "" }, "INVALID_ARGUMENT"},
		{func(r *aftersale.CreateReq) { r.Description = ptr(string(make([]rune, 501))) }, "INVALID_ARGUMENT"},
		{func(r *aftersale.CreateReq) { r.TradeNo = "" }, "INVALID_ARGUMENT"},
	}
	for i, c := range cases {
		req := createReq(typeRefundOnly, 100)
		c.mutate(req)
		if _, err := f.s.Create(ctx, req); !isCode(err, c.code) {
			t.Fatalf("case %d = %v, want %s", i, err, c.code)
		}
	}
	var n int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM aftersale`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("非法申请落库 %d 条, %v", n, err)
	}
	// 上一张已退 60 元、订单侧还没扣减时，网关传入的上限仍是 100 元：服务按本地退款记录只允许再退 40 元。
	first := createReq(typeRefundOnly, 100)
	first.AmountCents = 6000
	a, err := f.s.Create(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID}); err != nil {
		t.Fatal(err)
	}
	again := createReq(typeRefundOnly, 100)
	again.AmountCents = 4001
	if _, err := f.s.Create(ctx, again); !isCode(err, "AMOUNT_EXCEEDED") {
		t.Fatalf("超过剩余可退 = %v", err)
	}
	again.AmountCents = 4000
	if _, err := f.s.Create(ctx, again); err != nil {
		t.Fatalf("剩余可退 = %v", err)
	}
}

func TestCreateRollsBackWhenInsertCrossesApplicationDeadline(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	if _, err := f.s.db.ExecContext(ctx, `CREATE TRIGGER slow_aftersale_insert BEFORE INSERT ON aftersale
FOR EACH ROW SET @test_wait = SLEEP(1)`); err != nil {
		t.Fatal(err)
	}
	var deadline time.Time
	if err := f.s.db.QueryRowContext(ctx, `SELECT DATE_ADD(UTC_TIMESTAMP(3), INTERVAL 500000 MICROSECOND)`).Scan(&deadline); err != nil {
		t.Fatal(err)
	}
	req := createReq(typeRefundOnly, 100)
	req.ApplyDeadlineAtMs = new(deadline.UnixMilli())
	if _, err := f.s.Create(ctx, req); !isCode(err, "AFTERSALE_NOT_ALLOWED") {
		t.Fatalf("插入跨过截止时间后应拒绝：%v", err)
	}
	var n int
	if err := f.s.db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM aftersale)
+ (SELECT COUNT(*) FROM aftersale_log) + (SELECT COUNT(*) FROM outbox)`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("过期申请不得保留售后、日志或事件：%d，%v", n, err)
	}
}

// 拒绝 → 介入（重新进行中）；撤销只在退款开始前；拒绝后同一订单行另开新单时不能再申请介入。
func TestRejectEscalateCancel(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("拒绝无理由 = %v", err)
	}
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID, Reason: ptr("商品无问题")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: a.GetAsNo(), BuyerId: buyerID, Note: ptr("  ")}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("介入无理由 = %v", err)
	}
	got, err := f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: a.GetAsNo(), BuyerId: buyerID, Note: ptr("商品确实有划痕")})
	if err != nil || got.GetStatus() != stEscalated {
		t.Fatalf("escalate = %+v, %v", got, err)
	}
	if tags := f.events(t, a.GetAsNo()); fmt.Sprint(tags) != "[opened closed opened]" {
		t.Fatalf("事件序列 = %v", tags)
	}
	// 介入中仍占用订单行的进行中名额。
	if _, err := f.s.Create(ctx, createReq(typeRefundOnly, 100)); !isCode(err, "AFTERSALE_EXISTS") {
		t.Fatalf("介入中再申请 = %v", err)
	}

	// 拒绝后另开新单，旧单不能再申请介入。
	b := f.create(t, typeRefundOnly, 200)
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: b.GetAsNo(), ShopId: shopID, Reason: ptr("商品无问题")}); err != nil {
		t.Fatal(err)
	}
	f.create(t, typeRefundOnly, 200)
	if _, err := f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: b.GetAsNo(), BuyerId: buyerID, Note: ptr("理由")}); !isCode(err, "AFTERSALE_EXISTS") {
		t.Fatalf("新单进行中时介入 = %v", err)
	}

	// 退货退款在等待寄回时可以撤销，退款开始后不可以。
	c := f.create(t, typeReturn, 300)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: c.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	got, err = f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: c.GetAsNo(), BuyerId: buyerID})
	if err != nil || got.GetStatus() != stCancelled {
		t.Fatalf("cancel returning = %+v, %v", got, err)
	}
	if tags := f.events(t, c.GetAsNo()); fmt.Sprint(tags) != "[opened approved closed]" {
		t.Fatalf("事件序列 = %v", tags)
	}
	d := f.create(t, typeRefundOnly, 400)
	f.r.setFail("refund", errors.New("通道超时"))
	f.approveRefunding(t, d.GetAsNo())
	if _, err := f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: d.GetAsNo(), BuyerId: buyerID}); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("退款中撤销 = %v", err)
	}
}

// Saga 断点续跑：任一步骤失败时停在 refunding，不发 refunded；重放时已完成的步骤不重做，失败步骤重试一次后继续。
func TestSagaResumeFromFailedStep(t *testing.T) {
	cases := []struct {
		failAt string
		want   map[string]int // 重放完成后各步骤的累计调用次数
	}{
		{"freeze", map[string]int{"freeze": 2, "refund": 1, "post": 1}},
		{"refund", map[string]int{"freeze": 1, "refund": 2, "post": 1}},
		{"post", map[string]int{"freeze": 1, "refund": 1, "post": 2}},
	}
	for _, c := range cases {
		t.Run(c.failAt, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			a := f.create(t, typeRefundOnly, 100)
			f.r.setFail(c.failAt, errors.New("下游失败"))
			f.approveRefunding(t, a.GetAsNo())
			if got := f.status(t, a.GetAsNo()); got != stRefunding {
				t.Fatalf("失败后 = %s", got)
			}
			if tags := f.events(t, a.GetAsNo()); fmt.Sprint(tags) != "[opened approved]" {
				t.Fatalf("未完成不得发 refunded: %v", tags)
			}
			f.r.setFail(c.failAt, nil)
			for range 2 {
				if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo()}); err != nil {
					t.Fatal(err)
				}
			}
			if got := f.status(t, a.GetAsNo()); got != stRefunded {
				t.Fatalf("续跑后 = %s", got)
			}
			for step, want := range c.want {
				if f.r.count(step) != want {
					t.Fatalf("步骤 %s 调用 %d 次, want %d", step, f.r.count(step), want)
				}
			}
			if tags := f.events(t, a.GetAsNo()); fmt.Sprint(tags) != "[opened approved refunded]" {
				t.Fatalf("事件序列 = %v", tags)
			}
		})
	}
}

// 两个执行者并发 ResumeRefund：每个资金步骤只调用一次。
func TestConcurrentResumeSingleStepExecution(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	f.r.setFail("freeze", errors.New("冻结失败"))
	f.approveRefunding(t, a.GetAsNo())
	f.r.setFail("freeze", nil)
	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [2]error
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, results[i] = f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo()})
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range results {
		if err != nil {
			t.Fatalf("resume[%d] = %v", i, err)
		}
	}
	if f.r.count("freeze") != 2 || f.r.count("refund") != 1 || f.r.count("post") != 1 {
		t.Fatalf("并发重放每步只应调用一次: %v", f.r.calls)
	}
}

// 崩溃遗留 running：租约过期后用相同参数重放，不重复执行已完成的步骤。
func TestResumeReplaysExpiredRunningStep(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	f.r.setFail("refund", errors.New("通道超时"))
	f.approveRefunding(t, a.GetAsNo())
	f.r.setFail("refund", nil)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE refund_saga_step SET status='running', lease_until=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND WHERE step_no=1`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo()}); err != nil {
		t.Fatal(err)
	}
	if f.status(t, a.GetAsNo()) != stRefunded || f.r.count("freeze") != 1 || f.r.count("refund") != 2 || f.r.count("post") != 1 {
		t.Fatalf("running 重放后 = %s %v", f.status(t, a.GetAsNo()), f.r.calls)
	}
}

// approved 中间态（同意后进程崩溃）：ResumeRefund 补做迁移并完成退款；非退款状态不得触发资金步骤。
func TestResumeRefundStatuses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	if _, err := f.s.move(ctx, a.GetAsNo(), "", 0, change{from: []string{stRequested}, to: stApproved, actor: "merchant", action: "商家同意退款"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo()}); err != nil || f.status(t, a.GetAsNo()) != stRefunded {
		t.Fatalf("approved 恢复 = %v, %s", err, f.status(t, a.GetAsNo()))
	}
	refunds := f.r.count("refund")
	b := f.create(t, typeReturn, 200)
	if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: b.GetAsNo()}); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("requested resume = %v", err)
	}
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: b.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: b.GetAsNo()}); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("returning resume = %v", err)
	}
	if f.r.count("refund") != refunds {
		t.Fatal("非退款状态不得打款")
	}
}

// 平台关闭只允许申请中、介入中、已裁决。
func TestCloseAllowedStatuses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	got, err := f.s.Close(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo(), Reason: ptr("重复申请")})
	if err != nil || got.GetStatus() != stClosed {
		t.Fatalf("close = %+v, %v", got, err)
	}
	b := f.create(t, typeReturn, 200)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: b.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Close(ctx, &aftersale.SystemReq{AsNo: b.GetAsNo()}); !errs.Is(err, errs.Conflict("")) {
		t.Fatalf("returning close = %v", err)
	}
}

// 并发申请同一订单行：只成功一张，其余为 AFTERSALE_EXISTS。
func TestConcurrentCreateDuplicate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [8]error
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, results[i] = f.s.Create(ctx, createReq(typeRefundOnly, 600))
		}(i)
	}
	close(start)
	wg.Wait()
	var ok, exists int
	for _, err := range results {
		switch {
		case err == nil:
			ok++
		case isCode(err, "AFTERSALE_EXISTS"):
			exists++
		default:
			t.Fatalf("并发创建错误 = %v", err)
		}
	}
	if ok != 1 || exists != len(results)-1 {
		t.Fatalf("并发创建: 成功=%d 已存在=%d", ok, exists)
	}
}

// 超时扫描：仅退款 48 小时自动同意并退款；退货退款不自动同意；未寄回关闭；未确认收货自动确认；到达续跑时间的 Saga 续跑。
func TestSweepTimeouts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	expire := func(asNo string) {
		t.Helper()
		if _, err := f.s.db.ExecContext(ctx, `UPDATE aftersale SET deadline_at=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND, updated_at=UTC_TIMESTAMP(3) - INTERVAL 2 MINUTE WHERE as_no=?`, asNo); err != nil {
			t.Fatal(err)
		}
	}
	refundOnly := f.create(t, typeRefundOnly, 100)
	expire(refundOnly.GetAsNo())
	notDue := f.create(t, typeRefundOnly, 101)
	returnRequested := f.create(t, typeReturn, 200)
	expire(returnRequested.GetAsNo())
	notShipped := f.create(t, typeReturn, 300)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: notShipped.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	expire(notShipped.GetAsNo())
	notConfirmed := f.create(t, typeReturn, 400)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: notConfirmed.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SubmitReturn(ctx, &aftersale.ReturnShipmentReq{AsNo: notConfirmed.GetAsNo(), BuyerId: buyerID, Carrier: "中通快递", WaybillNo: "ZT20261117001"}); err != nil {
		t.Fatal(err)
	}
	// 模拟七天前的真实签收；填单本身没有确认期限。
	if _, err := f.s.db.Exec("UPDATE aftersale SET created_at=created_at-INTERVAL 10 DAY WHERE as_no=?", notConfirmed.AsNo); err != nil {
		t.Fatal(err)
	}
	if err := deliverForTest(t, f, notConfirmed.AsNo, "中通快递", "ZT20261117001", time.Now().Add(-returnWindow-time.Minute)); err != nil {
		t.Fatal(err)
	}
	stuck := f.create(t, typeRefundOnly, 500)
	f.r.setFail("post", errors.New("结算不可用"))
	f.approveRefunding(t, stuck.GetAsNo())
	f.r.setFail("post", nil)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE refund_saga SET next_retry_at=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND WHERE as_no=?`, stuck.GetAsNo()); err != nil {
		t.Fatal(err)
	}

	n, err := f.s.SweepTimeouts(ctx, 100)
	if err != nil || n != 4 {
		t.Fatalf("sweep = %d, %v", n, err)
	}
	for asNo, want := range map[string]string{
		refundOnly.GetAsNo(): stRefunded, notDue.GetAsNo(): stRequested, returnRequested.GetAsNo(): stRequested,
		notShipped.GetAsNo(): stClosed, notConfirmed.GetAsNo(): stRefunded, stuck.GetAsNo(): stRefunded,
	} {
		if got := f.status(t, asNo); got != want {
			t.Fatalf("%s = %s, want %s", asNo, got, want)
		}
	}
	got, err := f.s.GetForBuyer(ctx, &aftersale.BuyerReq{AsNo: refundOnly.GetAsNo(), BuyerId: buyerID})
	if err != nil || got.GetLogs()[1].GetActor() != "system" || got.GetLogs()[1].GetAction() != "商家超时未处理，自动同意退款" {
		t.Fatalf("自动同意的协商记录 = %+v, %v", got.GetLogs(), err)
	}
	if tags := f.events(t, notShipped.GetAsNo()); fmt.Sprint(tags) != "[opened approved closed]" {
		t.Fatalf("超时关闭事件 = %v", tags)
	}
	// 再扫一次没有可处理的单据。
	if n, err := f.s.SweepTimeouts(ctx, 100); err != nil || n != 0 {
		t.Fatalf("重复扫描 = %d, %v", n, err)
	}
}

// 买家列表：按申请时间倒序游标分页，每页 10 条；进行中与已结束分开；不含他人的单据。
func TestListByBuyer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var created []string
	for i := range 12 {
		created = append(created, f.create(t, typeRefundOnly, int64(1000+i)).GetAsNo())
	}
	other := createReq(typeRefundOnly, 2000)
	other.BuyerId = 8
	if _, err := f.s.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: created[0], BuyerId: buyerID}); err != nil {
		t.Fatal(err)
	}
	first, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "all"})
	if err != nil || len(first.GetItems()) != 10 || !first.GetHasMore() || first.NextCursor == nil || first.GetItems()[0].GetAsNo() != created[11] {
		t.Fatalf("第一页 = %d %v %v", len(first.GetItems()), first.GetHasMore(), err)
	}
	second, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "all", Cursor: first.NextCursor})
	if err != nil || len(second.GetItems()) != 2 || second.GetHasMore() || second.GetItems()[1].GetAsNo() != created[0] {
		t.Fatalf("第二页 = %+v, %v", second, err)
	}
	active, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "active"})
	if err != nil || len(active.GetItems()) != 10 || !active.GetHasMore() {
		t.Fatalf("进行中 = %+v, %v", active, err)
	}
	finished, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "finished"})
	if err != nil || len(finished.GetItems()) != 1 || finished.GetItems()[0].GetAsNo() != created[0] {
		t.Fatalf("已结束 = %+v, %v", finished, err)
	}
	if _, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "done"}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("非法状态 = %v", err)
	}
	if _, err := f.s.ListByBuyer(ctx, &aftersale.ListByBuyerReq{BuyerId: buyerID, Status: "all", Cursor: ptr("bad")}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("非法游标 = %v", err)
	}
}

// 商家列表：只含本店；状态过滤；进行中的按处理截止时间升序在前，已结束的在后；页码分页与各状态计数。
func TestListByShop(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	late := f.create(t, typeRefundOnly, 100)
	early := f.create(t, typeRefundOnly, 101)
	if _, err := f.s.db.ExecContext(ctx, `UPDATE aftersale SET deadline_at=deadline_at - INTERVAL 1 HOUR WHERE as_no=?`, early.GetAsNo()); err != nil {
		t.Fatal(err)
	}
	done := f.create(t, typeRefundOnly, 102)
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: done.GetAsNo(), ShopId: shopID, Reason: ptr("商品无问题")}); err != nil {
		t.Fatal(err)
	}
	other := createReq(typeRefundOnly, 103)
	other.ShopId = 6
	if _, err := f.s.Create(ctx, other); err != nil {
		t.Fatal(err)
	}
	page, err := f.s.ListByShop(ctx, &aftersale.ListByShopReq{ShopId: shopID, Statuses: []string{}, Page: 1, PageSize: 2})
	if err != nil || page.GetTotal() != 3 || len(page.GetItems()) != 2 || page.GetItems()[0].GetAsNo() != early.GetAsNo() || page.GetItems()[1].GetAsNo() != late.GetAsNo() {
		t.Fatalf("第一页 = %+v, %v", page, err)
	}
	if page.GetCounts()[stRequested] != 2 || page.GetCounts()[stRejected] != 1 {
		t.Fatalf("计数 = %v", page.GetCounts())
	}
	page, err = f.s.ListByShop(ctx, &aftersale.ListByShopReq{ShopId: shopID, Statuses: []string{}, Page: 2, PageSize: 2})
	if err != nil || len(page.GetItems()) != 1 || page.GetItems()[0].GetAsNo() != done.GetAsNo() {
		t.Fatalf("第二页 = %+v, %v", page, err)
	}
	page, err = f.s.ListByShop(ctx, &aftersale.ListByShopReq{ShopId: shopID, Statuses: []string{stRejected}, Page: 1, PageSize: 10})
	if err != nil || page.GetTotal() != 1 || page.GetItems()[0].GetAsNo() != done.GetAsNo() {
		t.Fatalf("按状态 = %+v, %v", page, err)
	}
	if _, err := f.s.ListByShop(ctx, &aftersale.ListByShopReq{ShopId: shopID, Page: 0, PageSize: 10}); !isCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("非法页码 = %v", err)
	}
}

// 每个订单行只返回本人最近的一张售后单。
func TestLatestByItems(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.create(t, typeRefundOnly, 100)
	if _, err := f.s.Cancel(ctx, &aftersale.BuyerReq{AsNo: old.GetAsNo(), BuyerId: buyerID}); err != nil {
		t.Fatal(err)
	}
	latest := f.create(t, typeReturn, 100)
	f.create(t, typeRefundOnly, 101)
	got, err := f.s.LatestByItems(ctx, &aftersale.LatestByItemsReq{BuyerId: buyerID, OrderItemIds: []int64{100, 102}})
	if err != nil || len(got.GetItems()) != 1 || got.GetItems()[0].GetAsNo() != latest.GetAsNo() {
		t.Fatalf("latest = %+v, %v", got, err)
	}
	got, err = f.s.LatestByItems(ctx, &aftersale.LatestByItemsReq{BuyerId: 8, OrderItemIds: []int64{100}})
	if err != nil || len(got.GetItems()) != 0 {
		t.Fatalf("他人查询 = %+v, %v", got, err)
	}
}

// 同一订单行的两张被拒售后单并发申请介入：订单行全部售后单先加锁，只有一张能重新进行中。
func TestConcurrentEscalateSameItem(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for round := range 10 {
		item := int64(700 + round)
		var rejected [2]string
		for i := range rejected {
			a := f.create(t, typeRefundOnly, item)
			if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID, Reason: ptr("商品无问题")}); err != nil {
				t.Fatal(err)
			}
			rejected[i] = a.GetAsNo()
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var results [2]error
		for i := range rejected {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				_, results[i] = f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: rejected[i], BuyerId: buyerID, Note: ptr("商品确实有划痕")})
			}(i)
		}
		close(start)
		wg.Wait()
		var ok, exists int
		for _, err := range results {
			switch {
			case err == nil:
				ok++
			case isCode(err, "AFTERSALE_EXISTS"):
				exists++
			default:
				t.Fatalf("第 %d 轮并发介入错误 = %v", round, err)
			}
		}
		if ok != 1 || exists != 1 {
			t.Fatalf("第 %d 轮并发介入: 成功=%d 已存在=%d", round, ok, exists)
		}
	}
}

// 旧单被拒后，同一订单行另一张售后单退款完成：旧单申请介入时按“快照实付 − 已退款合计”复核金额。
func TestEscalateRechecksRefundable(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	oldReq := createReq(typeRefundOnly, 100)
	oldReq.AmountCents = 5000
	old, err := f.s.Create(ctx, oldReq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Reject(ctx, &aftersale.ShopReq{AsNo: old.GetAsNo(), ShopId: shopID, Reason: ptr("商品无问题")}); err != nil {
		t.Fatal(err)
	}
	refundedReq := createReq(typeRefundOnly, 100)
	refundedReq.AmountCents = 6000
	refunded, err := f.s.Create(ctx, refundedReq)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: refunded.GetAsNo(), ShopId: shopID}); err != nil || got.GetStatus() != stRefunded {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	_, err = f.s.Escalate(ctx, &aftersale.BuyerReq{AsNo: old.GetAsNo(), BuyerId: buyerID, Note: ptr("商品确实有划痕")})
	if e, ok := errs.As(err); !ok || e.Code != "AMOUNT_EXCEEDED" || e.Message != "退款金额最多 ¥40.00" {
		t.Fatalf("超过剩余可退时介入 = %v", err)
	}
	if f.status(t, old.GetAsNo()) != stRejected {
		t.Fatal("金额复核失败不得改变状态")
	}
	var events int
	if err := f.s.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.as_no'))=?`, old.GetAsNo()).Scan(&events); err != nil || events != 2 {
		t.Fatalf("金额复核失败不得发事件: %d, %v", events, err)
	}
}

// 状态提交后 Saga 失败：同意 / 确认收货都返回退款中的详情而不是下游错误；错误记入错误日志（带售后单号），
// Saga 保持 running 等待续跑，续跑成功后完成退款。
func TestSagaFailureAfterCommitReturnsDetail(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	insufficient := errs.Business("INSUFFICIENT_BALANCE", "账户余额不足")
	f.r.setFail("freeze", insufficient)
	a := f.create(t, typeRefundOnly, 100)
	got, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: a.GetAsNo(), ShopId: shopID})
	if err != nil || got.GetStatus() != stRefunding {
		t.Fatalf("approve = %+v, %v", got, err)
	}
	actions := []string{}
	for _, l := range got.GetLogs() {
		actions = append(actions, l.GetAction())
	}
	if fmt.Sprint(actions) != "[申请仅退款 商家同意退款 开始退款]" {
		t.Fatalf("协商记录 = %v", actions)
	}

	b := f.create(t, typeReturn, 200)
	if _, err := f.s.Approve(ctx, &aftersale.ShopReq{AsNo: b.GetAsNo(), ShopId: shopID, ReturnAddress: ptr("地址")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SubmitReturn(ctx, &aftersale.ReturnShipmentReq{AsNo: b.GetAsNo(), BuyerId: buyerID, Carrier: "顺丰速运", WaybillNo: "SF12345678"}); err != nil {
		t.Fatal(err)
	}
	got, err = f.s.ConfirmReturn(ctx, &aftersale.ShopReq{AsNo: b.GetAsNo(), ShopId: shopID})
	if err != nil || got.GetStatus() != stRefunding {
		t.Fatalf("confirm = %+v, %v", got, err)
	}

	type record struct {
		Level string `json:"level"`
		AsNo  string `json:"as_no"`
		Err   string `json:"err"`
	}
	logged := map[string]record{}
	for _, line := range strings.Split(strings.TrimSpace(f.log.String()), "\n") {
		var r record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("日志 %q: %v", line, err)
		}
		logged[r.AsNo] = r
	}
	for _, asNo := range []string{a.GetAsNo(), b.GetAsNo()} {
		r := logged[asNo]
		if r.Level != "ERROR" || !strings.Contains(r.Err, "INSUFFICIENT_BALANCE") || !strings.Contains(r.Err, "freeze_merchant") {
			t.Fatalf("%s 的错误日志 = %+v（全部日志：%s）", asNo, r, f.log.String())
		}
		var sagaStatus string
		if err := f.s.db.QueryRow(`SELECT status FROM refund_saga WHERE as_no=?`, asNo).Scan(&sagaStatus); err != nil || sagaStatus != "running" {
			t.Fatalf("%s 的 Saga = %s, %v", asNo, sagaStatus, err)
		}
	}

	f.r.setFail("freeze", nil)
	for _, asNo := range []string{a.GetAsNo(), b.GetAsNo()} {
		if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: asNo}); err != nil || f.status(t, asNo) != stRefunded {
			t.Fatalf("%s 续跑 = %v, %s", asNo, err, f.status(t, asNo))
		}
	}
}

type sagaRow struct {
	status    string
	attempts  int
	step      int
	lastError string
	retryIn   sql.NullInt64 // next_retry_at 距现在的秒数
}

func (f *fixture) saga(t *testing.T, asNo string) sagaRow {
	t.Helper()
	var r sagaRow
	if err := f.s.db.QueryRow(`SELECT status, attempts, current_step, last_error, TIMESTAMPDIFF(SECOND, UTC_TIMESTAMP(3), next_retry_at) FROM refund_saga WHERE as_no=?`, asNo).
		Scan(&r.status, &r.attempts, &r.step, &r.lastError, &r.retryIn); err != nil {
		t.Fatal(err)
	}
	return r
}

// dueNow 让 Saga 立即到期（模拟退避时间已过）；offset 越大越早到期。
func (f *fixture) dueNow(t *testing.T, asNo string, offset int) {
	t.Helper()
	if _, err := f.s.db.Exec(`UPDATE refund_saga SET next_retry_at=UTC_TIMESTAMP(3) - INTERVAL ? SECOND WHERE as_no=?`, offset, asNo); err != nil {
		t.Fatal(err)
	}
}

// Saga 续跑退避与上限：未到期不续跑；可重试的失败按 1、2、4…分钟（封顶 30 分钟）退避，第 16 次失败置 failed 转人工并记错误日志，
// 之后扫描不再调用下游；人工 ResumeRefund 重新续跑完成退款。
func TestSagaRetryBackoffAndLimit(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	f.r.setFail("refund", errors.New("通道超时"))
	f.approveRefunding(t, a.GetAsNo())
	if r := f.saga(t, a.GetAsNo()); r.status != "running" || r.attempts != 1 || r.step != 1 || !strings.Contains(r.lastError, "通道超时") ||
		!r.retryIn.Valid || r.retryIn.Int64 < 55 || r.retryIn.Int64 > 60 {
		t.Fatalf("第一次失败后 Saga = %+v", r)
	}
	if n, err := f.s.SweepTimeouts(ctx, 100); err != nil || n != 0 || f.r.count("refund") != 1 {
		t.Fatalf("未到期扫描 = %d, %v, refund=%d", n, err, f.r.count("refund"))
	}
	for attempt := 2; attempt <= sagaMaxAttempts; attempt++ {
		f.dueNow(t, a.GetAsNo(), 1)
		n, err := f.s.SweepTimeouts(ctx, 100)
		if n != 0 || err == nil || !strings.Contains(err.Error(), "通道超时") {
			t.Fatalf("第 %d 次续跑 = %d, %v", attempt, n, err)
		}
		r := f.saga(t, a.GetAsNo())
		if attempt == sagaMaxAttempts {
			if r.status != "failed" || r.attempts != sagaMaxAttempts || r.retryIn.Valid {
				t.Fatalf("达到上限后 Saga = %+v", r)
			}
			break
		}
		want := int64(min(60<<(attempt-1), 1800))
		if r.status != "running" || r.attempts != attempt || !r.retryIn.Valid || r.retryIn.Int64 < want-5 || r.retryIn.Int64 > want {
			t.Fatalf("第 %d 次失败后 Saga = %+v，应退避 %d 秒", attempt, r, want)
		}
	}
	if !strings.Contains(f.log.String(), "退款 Saga 重试达到上限") || !strings.Contains(f.log.String(), a.GetAsNo()) {
		t.Fatalf("达到上限应记错误日志: %s", f.log.String())
	}
	if f.status(t, a.GetAsNo()) != stRefunding {
		t.Fatal("转人工后售后单仍为退款中")
	}
	f.dueNow(t, a.GetAsNo(), 1)
	if n, err := f.s.SweepTimeouts(ctx, 100); err != nil || n != 0 || f.r.count("refund") != sagaMaxAttempts {
		t.Fatalf("转人工后扫描 = %d, %v, refund=%d", n, err, f.r.count("refund"))
	}
	f.r.setFail("refund", nil)
	if _, err := f.s.ResumeRefund(ctx, &aftersale.SystemReq{AsNo: a.GetAsNo()}); err != nil {
		t.Fatal(err)
	}
	if r := f.saga(t, a.GetAsNo()); f.status(t, a.GetAsNo()) != stRefunded || r.status != "done" || r.attempts != 0 || r.step != len(refundSteps) || r.retryIn.Valid {
		t.Fatalf("人工续跑后 = %s %+v", f.status(t, a.GetAsNo()), r)
	}
}

// 业务拒绝（4xx 不可重试，如余额不足、超出可退）更快转人工：第 3 次失败即置 failed。
func TestSagaBusinessErrorFailsFast(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.create(t, typeRefundOnly, 100)
	f.r.setFail("refund", errs.Business("REFUND_EXCEEDED", "退款金额超过可退金额"))
	f.approveRefunding(t, a.GetAsNo())
	for attempt := 2; attempt <= sagaMaxBusinessAttempts; attempt++ {
		f.dueNow(t, a.GetAsNo(), 1)
		if _, err := f.s.SweepTimeouts(ctx, 100); !isCode(err, "REFUND_EXCEEDED") {
			t.Fatalf("第 %d 次续跑 = %v", attempt, err)
		}
	}
	if r := f.saga(t, a.GetAsNo()); r.status != "failed" || r.attempts != sagaMaxBusinessAttempts || !strings.Contains(r.lastError, "REFUND_EXCEEDED") {
		t.Fatalf("业务拒绝 Saga = %+v", r)
	}
}

// 永久失败的单据不再挤占扫描名额：它失败后退避，排在后面的中断 Saga（已退款未出账）得以续跑。
func TestSagaSweepNotStarvedByPermanentFailure(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	stuck := f.create(t, typeRefundOnly, 100)
	f.r.setFailAs(stuck.GetAsNo(), errs.Business("INSUFFICIENT_BALANCE", "账户余额不足"))
	f.approveRefunding(t, stuck.GetAsNo())
	pending := f.create(t, typeRefundOnly, 200)
	f.r.setFail("post", errors.New("结算不可用"))
	f.approveRefunding(t, pending.GetAsNo())
	f.r.setFail("post", nil)
	// 永久失败的单据更早到期。
	f.dueNow(t, stuck.GetAsNo(), 120)
	f.dueNow(t, pending.GetAsNo(), 60)
	if _, err := f.s.SweepTimeouts(ctx, 1); !isCode(err, "INSUFFICIENT_BALANCE") {
		t.Fatalf("第一轮 = %v", err)
	}
	if n, err := f.s.SweepTimeouts(ctx, 1); err != nil || n != 1 {
		t.Fatalf("第二轮 = %d, %v", n, err)
	}
	if f.status(t, pending.GetAsNo()) != stRefunded || f.r.count("refund") != 1 {
		t.Fatalf("中断的 Saga 应完成: %s, refund=%d", f.status(t, pending.GetAsNo()), f.r.count("refund"))
	}
	if r := f.saga(t, stuck.GetAsNo()); r.status != "running" || r.attempts != 2 || !r.retryIn.Valid || r.retryIn.Int64 < 100 {
		t.Fatalf("永久失败的 Saga = %+v", r)
	}
}

// 启动检查：迁移 0003 之前的售后单（trade_no 为空、快照为空）仍可能推进时拒绝启动，错误里列出单号；已结束的旧单不影响。
func TestCheckLegacyData(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, typeRefundOnly, 100)
	if err := f.s.CheckLegacyData(ctx); err != nil {
		t.Fatalf("没有旧数据 = %v", err)
	}
	legacy := func(asNo, status string, item int64) {
		t.Helper()
		if _, err := f.s.db.ExecContext(ctx, `INSERT INTO aftersale (as_no, order_no, order_item_id, buyer_id, shop_id, type, status, quantity, amount_cents, active_slot,
deadline_at, created_at, updated_at) VALUES (?, 'O-old', ?, ?, ?, ?, ?, 1, 1000, 1, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
			asNo, item, buyerID, shopID, typeRefundOnly, status); err != nil {
			t.Fatal(err)
		}
	}
	for i, status := range []string{stClosed, stCancelled} {
		legacy(fmt.Sprintf("A-old-%s", status), status, int64(900+i))
	}
	if err := f.s.CheckLegacyData(ctx); err != nil {
		t.Fatalf("已结束的旧单 = %v", err)
	}
	legacy("A-old-refunded", stRefunded, 909)
	legacy("A-old-refunding", stRefunding, 910)
	legacy("A-old-rejected", stRejected, 911)
	err := f.s.CheckLegacyData(ctx)
	if err == nil || !strings.Contains(err.Error(), "3 张") || !strings.Contains(err.Error(), "A-old-refunded") || !strings.Contains(err.Error(), "A-old-refunding") || !strings.Contains(err.Error(), "A-old-rejected") {
		t.Fatalf("未结束的旧单 = %v", err)
	}
}

// 旧版本在迁移状态与创建 Saga 之间崩溃留下的 approved / refunding 单据（没有 Saga）：扫描补建 Saga 并完成退款；
// 补建后失败的按退避续跑，不会每分钟重复调用。
func TestSweepRefundingWithoutSaga(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	approved := f.create(t, typeRefundOnly, 100)
	if _, err := f.s.move(ctx, approved.GetAsNo(), "", 0, change{from: []string{stRequested}, to: stApproved, actor: "merchant", action: "商家同意退款"}); err != nil {
		t.Fatal(err)
	}
	refunding := f.create(t, typeRefundOnly, 200)
	if _, err := f.s.move(ctx, refunding.GetAsNo(), "", 0, change{from: []string{stRequested}, to: stRefunding, actor: "merchant", action: "确认收到退货"}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.s.SweepTimeouts(ctx, 100); err != nil || n != 0 {
		t.Fatalf("不足 1 分钟不补建 = %d, %v", n, err)
	}
	if _, err := f.s.db.ExecContext(ctx, `UPDATE aftersale SET updated_at=UTC_TIMESTAMP(3) - INTERVAL 2 MINUTE`); err != nil {
		t.Fatal(err)
	}
	f.r.setFailAs(refunding.GetAsNo(), errors.New("通道超时"))
	n, err := f.s.SweepTimeouts(ctx, 100)
	if n != 1 || err == nil || !strings.Contains(err.Error(), "通道超时") {
		t.Fatalf("补建扫描 = %d, %v", n, err)
	}
	if f.status(t, approved.GetAsNo()) != stRefunded {
		t.Fatalf("approved 补建后 = %s", f.status(t, approved.GetAsNo()))
	}
	if r := f.saga(t, refunding.GetAsNo()); r.status != "running" || r.attempts != 1 || !r.retryIn.Valid || r.retryIn.Int64 < 55 {
		t.Fatalf("补建后失败的 Saga = %+v", r)
	}
	if n, err := f.s.SweepTimeouts(ctx, 100); err != nil || n != 0 {
		t.Fatalf("补建后未到期 = %d, %v", n, err)
	}
}
