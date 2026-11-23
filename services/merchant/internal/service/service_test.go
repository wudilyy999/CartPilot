package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	merchant "github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
)

type fixture struct {
	s  *Service
	db *sql.DB
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := testkit.MySQL(t, "../../migrations")
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	box, err := pii.New(map[uint16][]byte{1: []byte("0123456789abcdef0123456789abcdef")}, 1, []byte("fedcba9876543210fedcba9876543210"))
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{s: New(db, ids, box), db: db}
}

func ptr[T any](v T) *T { return &v }

func jsonEqual(a, b string) bool {
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		return false
	}
	return reflect.DeepEqual(x, y)
}

func appInput(staff int64, code string) *merchant.ApplicationInput {
	return &merchant.ApplicationInput{ApplicantStaffId: staff, EntityType: "enterprise", EntityName: "店铺主体",
		CreditCode: code, LegalPerson: "法人", Contact: "联系人", ShopName: ptr("店铺" + code),
		CategoryIds: []int64{1}, LicenseImages: []string{uuid.NewString()}}
}

// submit 以申请当前版本提交审核。
func submit(ctx context.Context, f *fixture, a *merchant.Application) (*merchant.Application, error) {
	var pngImage bytes.Buffer
	if err := png.Encode(&pngImage, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		return nil, err
	}
	for _, key := range a.GetInput().GetLicenseImages() {
		if _, err := f.db.ExecContext(ctx, `INSERT INTO license_image (object_key,staff_id,content_type,content) VALUES (?,?,'image/png',?) ON DUPLICATE KEY UPDATE object_key=object_key`,
			key, a.GetInput().GetApplicantStaffId(), pngImage.Bytes()); err != nil {
			return nil, err
		}
	}
	return f.s.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: a.GetId(), ApplicantStaffId: a.GetInput().GetApplicantStaffId(), Version: a.GetVersion()})
}

// nextStaff 为每个测试店铺分配不同申请人手机号（同一申请人只能有一份申请）。
var nextStaff int64

// approve 经运营审核决定接口通过申请（同事务建店），返回店铺 id。
func approve(t *testing.T, f *fixture, id int64) int64 {
	t.Helper()
	a, err := f.s.DecideApplication(context.Background(), &merchant.DecideApplicationReq{
		ApplicationId: id, Approve: true, Version: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	return a.GetShopId()
}

func (f *fixture) approvedShop(t *testing.T, name, code string) int64 {
	t.Helper()
	ctx := context.Background()
	// 申请人是已登录的员工账号（与网关一致），每个测试店铺用不同手机号。
	nextStaff++
	staff, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: fmt.Sprintf("139%08d", nextStaff), Password: "voyacart1", Name: ptr("店主")})
	if err != nil {
		t.Fatal(err)
	}
	in := appInput(staff, code)
	in.ShopName = &name
	a, err := f.s.CreateApplication(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, a); err != nil {
		t.Fatal(err)
	}
	return approve(t, f, a.GetId())
}

// 申请草稿 → 提交 → 同一信用代码的第二个有效申请被拒。
func TestApplicationSubmitAndCreditUniqueness(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.s.CreateApplication(ctx, appInput(1, "CODE-1"))
	if err != nil || a.GetStatus() != "draft" || a.GetVersion() != 0 {
		t.Fatalf("create = %+v, %v", a, err)
	}
	got, err := f.s.GetCurrentApplication(ctx, &merchant.ByStaffReq{ApplicantStaffId: 1})
	if err != nil || got.GetId() != a.GetId() {
		t.Fatalf("current = %+v, %v", got, err)
	}
	submitted, err := submit(ctx, f, a)
	if err != nil || submitted.GetStatus() != "pending_review" {
		t.Fatalf("submit = %+v, %v", submitted, err)
	}
	b, err := f.s.CreateApplication(ctx, appInput(2, "CODE-1"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = submit(ctx, f, b)
	e, ok := errs.As(err)
	if !ok || e.Code != "CREDIT_CODE_ACTIVE" {
		t.Fatalf("重复提交 = %v", err)
	}
}

func TestSaveApplicationVersion(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.s.CreateApplication(ctx, appInput(1, "CODE-1"))
	if err != nil {
		t.Fatal(err)
	}
	in := appInput(1, "CODE-1")
	in.EntityName = "新名称"
	saved, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: a.GetId(), Version: 0, Input: in})
	if err != nil || saved.GetVersion() != 1 || saved.GetInput().GetEntityName() != "新名称" {
		t.Fatalf("save = %+v, %v", saved, err)
	}
	if _, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: a.GetId(), Version: 0, Input: in}); !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("旧版本 = %v, want VERSION_MISMATCH", err)
	}
	if _, err := submit(ctx, f, a); !errs.Is(err, errs.VersionMismatch) {
		t.Fatalf("旧版本提交 = %v, want VERSION_MISMATCH", err)
	}
	other := appInput(2, "CODE-1")
	if _, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: a.GetId(), Version: 1, Input: other}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人保存 = %v, want NOT_FOUND", err)
	}
	if _, err := submit(ctx, f, saved); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SaveApplication(ctx, &merchant.SaveApplicationReq{Id: a.GetId(), Version: 1, Input: in}); err == nil {
		t.Fatal("pending_review 应拒绝保存")
	}
}

// 审核通过只能成功一次：重复审核返回冲突，只建一家店、只发布一次 merchant.approved。
func TestApproveOnceAndOutbox(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.s.CreateApplication(ctx, appInput(1, "CODE-1"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: a.GetId(), Approve: true, Version: 0}); !hasCode(err, "CONFLICT") {
		t.Fatalf("草稿审核 = %v", err)
	}
	if _, err := submit(ctx, f, a); err != nil {
		t.Fatal(err)
	}
	shopID := approve(t, f, a.GetId())
	if sh, err := f.s.GetShop(ctx, &merchant.ByIdReq{Id: shopID}); err != nil || sh.GetStatus() != "active" || sh.GetName() != "店铺CODE-1" {
		t.Fatalf("建店 = %+v, %v", sh, err)
	}
	if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: a.GetId(), Approve: true, Version: 2}); !hasCode(err, "CONFLICT") {
		t.Fatalf("重复审核 = %v", err)
	}
	var n int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM outbox WHERE JSON_EXTRACT(payload, '$.event_type')=?`, "merchant.approved").Scan(&n); err != nil || n != 1 {
		t.Fatalf("outbox = %d, %v", n, err)
	}
	if err := f.s.CheckLegacyData(ctx); err != nil {
		t.Fatal(err)
	}
}

// 旧版本留下的“已通过但未建店”的申请让启动检查失败，改回 pending_review 并重新审核后通过。
func TestCheckLegacyApprovedWithoutShop(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.s.CreateApplication(ctx, appInput(31, "CODE-LEGACY"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE merchant_application SET status='approved', version=version+1 WHERE id=?`, a.GetId()); err != nil {
		t.Fatal(err)
	}
	if err := f.s.CheckLegacyData(ctx); err == nil || !strings.Contains(err.Error(), fmt.Sprint(a.GetId())) {
		t.Fatalf("存量检查 = %v", err)
	}
	if _, err := f.db.Exec(`UPDATE merchant_application SET status='pending_review' WHERE id=?`, a.GetId()); err != nil {
		t.Fatal(err)
	}
	got, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: a.GetId(), Approve: true, Version: 2})
	if err != nil || got.GetShopId() == 0 {
		t.Fatalf("重新审核 = %+v, %v", got, err)
	}
	if err := f.s.CheckLegacyData(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestShopStatusAndStaff(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "店A", "CODE-A")
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "terminated"}); err == nil {
		t.Fatal("非法状态应拒绝")
	}
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "frozen"}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.s.GetShop(ctx, &merchant.ByIdReq{Id: shopID}); err != nil || got.GetStatus() != "frozen" {
		t.Fatalf("frozen = %+v, %v", got, err)
	}
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	accountID, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13800000009", Password: "voyacart9"})
	if err != nil || accountID == 0 {
		t.Fatalf("account = %d, %v", accountID, err)
	}
	if _, err := f.s.AddShopStaff(ctx, &merchant.AddShopStaffReq{ShopId: shopID, AccountId: accountID, Role: "operator"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddShopStaff(ctx, &merchant.AddShopStaffReq{ShopId: shopID, AccountId: accountID, Role: "operator"}); err == nil {
		t.Fatal("重复关联应拒绝")
	}
	staff, err := f.s.ListShopStaff(ctx, &merchant.ListShopStaffReq{ShopId: shopID})
	// 建店已自动关联申请人店主，再手工关联一名员工。
	if err != nil || len(staff.GetItems()) != 2 || staff.GetItems()[1].GetAccountId() != accountID {
		t.Fatalf("staff = %+v, %v", staff, err)
	}
	shops, err := f.s.ListShops(ctx, &merchant.ListShopsReq{AccountId: accountID})
	if err != nil || len(shops.GetItems()) != 1 || shops.GetItems()[0].GetId() != shopID {
		t.Fatalf("shops = %+v, %v", shops, err)
	}
}

func TestSetShopCategoriesReplace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "店B", "CODE-B")
	if _, err := f.s.SetShopCategories(ctx, &merchant.SetShopCategoriesReq{ShopId: shopID, CategoryIds: []int64{1, 2, 3}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetShopCategories(ctx, &merchant.SetShopCategoriesReq{ShopId: shopID, CategoryIds: []int64{3, 4}}); err != nil {
		t.Fatal(err)
	}
	ids, err := f.s.ListShopCategories(ctx, &merchant.ByIdReq{Id: shopID})
	if err != nil || len(ids) != 2 || ids[0] != 3 || ids[1] != 4 {
		t.Fatalf("categories = %v, %v", ids, err)
	}
}

func TestShippingTemplateSaveAndGet(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "店C", "CODE-C")
	in := &merchant.ShippingTemplateInput{ShopId: shopID, ChargeBy: "quantity", Rules: `[{"first":1}]`,
		FreeThresholdCents: 1000, ExcludedRegions: `["XZ"]`}
	created, err := f.s.SaveShippingTemplate(ctx, &merchant.SaveShippingTemplateReq{Input: in})
	if err != nil || created.GetId() == 0 {
		t.Fatalf("create = %+v, %v", created, err)
	}
	got, err := f.s.GetShippingTemplate(ctx, &merchant.ByIdReq{Id: created.GetId()})
	if err != nil || got.GetInput().GetFreeThresholdCents() != 1000 || !jsonEqual(got.GetInput().GetRules(), in.GetRules()) {
		t.Fatalf("get = %+v, %v", got, err)
	}
	in.FreeThresholdCents = 2000
	updated, err := f.s.SaveShippingTemplate(ctx, &merchant.SaveShippingTemplateReq{Id: &[]int64{created.GetId()}[0], Input: in})
	if err != nil || updated.GetId() != created.GetId() {
		t.Fatalf("update = %+v, %v", updated, err)
	}
	got, err = f.s.GetShippingTemplate(ctx, &merchant.ByIdReq{Id: created.GetId()})
	if err != nil || got.GetInput().GetFreeThresholdCents() != 2000 {
		t.Fatalf("updated get = %+v, %v", got, err)
	}
	if _, err := f.s.SaveShippingTemplate(ctx, &merchant.SaveShippingTemplateReq{Id: ptr(int64(999)), Input: in}); err == nil {
		t.Fatal("更新不存在的模板应拒绝")
	}
}

// 审核决定：并发两审核员只有一个成功；经营类目与佣金方案随建店落地。
func TestDecideApplicationConcurrent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, err := f.s.CreateApplication(ctx, appInput(7, "CODE-D"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, a); err != nil {
		t.Fatal(err)
	}
	const reviewers = 2
	results := make([]error, reviewers)
	var wg sync.WaitGroup
	for i := 0; i < reviewers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{
				ApplicationId: a.GetId(), Approve: true, Version: 1,
			})
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if _, yes := errs.As(err); !yes {
			t.Fatalf("并发审核错误 = %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("成功审核数 = %d, want 1", ok)
	}
	got, err := f.s.GetById(ctx, &merchant.ByIdReq{Id: a.GetId()})
	if err != nil || got.GetStatus() != "approved" || got.GetVersion() != 2 {
		t.Fatalf("申请状态 = %+v, %v", got, err)
	}
}

func TestDecideApplicationRejectAndApprove(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	// 驳回写入原因，不建店。
	a, err := f.s.CreateApplication(ctx, appInput(8, "CODE-R"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, a); err != nil {
		t.Fatal(err)
	}
	reason := "资料不全"
	rejected, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{
		ApplicationId: a.GetId(), Version: 1, RejectReason: &reason,
	})
	if err != nil || rejected.GetStatus() != "rejected" || rejected.GetRejectReason() != reason || rejected.GetShopId() != 0 {
		t.Fatalf("驳回 = %+v, %v", rejected, err)
	}
	if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{
		ApplicationId: a.GetId(), Approve: true, Version: 1,
	}); err == nil {
		t.Fatal("旧版本不应重复审核")
	}

	// 通过即建店：佣金方案、经营类目、店主与默认运费模板一并落地。
	b, err := f.s.CreateApplication(ctx, appInput(9, "CODE-P"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := submit(ctx, f, b); err != nil {
		t.Fatal(err)
	}
	plan := int64(42)
	approved, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{
		ApplicationId: b.GetId(), Approve: true, CommissionPlanId: &plan,
		CategoryIds: []int64{3, 5, 3}, Version: 1,
	})
	if err != nil || approved.GetStatus() != "approved" {
		t.Fatalf("通过 = %+v, %v", approved, err)
	}
	sh, err := f.s.GetShop(ctx, &merchant.ByIdReq{Id: approved.GetShopId()})
	if err != nil || sh.GetCommissionPlanId() != plan {
		t.Fatalf("建店 = %+v, %v", sh, err)
	}
	var owner int64
	if err := f.db.QueryRow(`SELECT account_id FROM shop_staff WHERE shop_id=? AND role='owner'`, sh.GetId()).Scan(&owner); err != nil || owner != 9 {
		t.Fatalf("店主 = %d, %v", owner, err)
	}
	var templates int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM shipping_template WHERE shop_id=? AND charge_by='quantity'`, sh.GetId()).Scan(&templates); err != nil || templates != 1 {
		t.Fatalf("默认运费模板 = %d, %v", templates, err)
	}
	cats, err := f.s.ListShopCategories(ctx, &merchant.ByIdReq{Id: sh.GetId()})
	if err != nil || len(cats) != 2 || cats[0] != 3 || cats[1] != 5 {
		t.Fatalf("经营类目 = %v, %v", cats, err)
	}
}

// 同一店铺并发替换类目：结果必须是某一次完整写入，不出现并集或 500。
func TestSetShopCategoriesConcurrentReplace(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "并发类目店", "CODE-CON")
	var wg sync.WaitGroup
	sets := [][]int64{{1, 2, 3}, {4, 5}, {6, 6, 7}}
	for _, set := range sets {
		wg.Add(1)
		go func(ids []int64) {
			defer wg.Done()
			if _, err := f.s.SetShopCategories(ctx, &merchant.SetShopCategoriesReq{ShopId: shopID, CategoryIds: ids}); err != nil {
				t.Errorf("设置类目 %v: %v", ids, err)
			}
		}(set)
	}
	wg.Wait()
	got, err := f.s.ListShopCategories(ctx, &merchant.ByIdReq{Id: shopID})
	if err != nil {
		t.Fatal(err)
	}
	matched := false
	for _, set := range sets {
		want := append([]int64(nil), set...)
		sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
		uniq := want[:0]
		for _, id := range want {
			if len(uniq) == 0 || uniq[len(uniq)-1] != id {
				uniq = append(uniq, id)
			}
		}
		if reflect.DeepEqual(got, uniq) {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("并发替换结果 %v 不属于任一次完整写入", got)
	}
}

// 冻结/解冻按 from→to 发布顺序消息。
func TestSetShopStatusOutbox(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "状态事件店", "CODE-EV")
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "frozen"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "frozen"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	rows, err := f.db.Query(`SELECT JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type')), tag, sharding_key, JSON_TYPE(JSON_EXTRACT(payload, '$.data.shop_id')),
	JSON_EXTRACT(payload, '$.data.state_version') FROM outbox WHERE topic='vc_merchant' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type')) IN ('merchant.frozen', 'merchant.unfrozen')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var eventType, tag, key, idType string
		var version int64
		if err := rows.Scan(&eventType, &tag, &key, &idType, &version); err != nil {
			t.Fatal(err)
		}
		if eventType == "merchant.frozen" && version != 2 || eventType == "merchant.unfrozen" && version != 3 {
			t.Fatalf("店铺状态事件 %s 版本 = %d", eventType, version)
		}
		if key != fmt.Sprint(shopID) {
			t.Fatalf("sharding_key = %q, want %d", key, shopID)
		}
		// 订阅方按标签过滤（docs/platform/10 §1），ID 在消息中一律为字符串。
		if "merchant."+tag != eventType || idType != "STRING" {
			t.Fatalf("事件 %s 标签=%s shop_id 类型=%s", eventType, tag, idType)
		}
		counts[eventType]++
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if counts["merchant.frozen"] != 1 || counts["merchant.unfrozen"] != 1 {
		t.Fatalf("事件计数 = %v", counts)
	}
}

// 审核通过在同一事务内建店：店名取申请的 shop_name，佣金方案、经营类目、店主、默认运费模板与 merchant.approved 一并写入，返回的申请带 shop_id。
// 店名已被其他店铺占用时整体回滚：申请保持 pending_review、不占店铺，返回 SHOP_NAME_EXISTS，运营可以驳回让商家改名。
func TestApproveCreatesShopInSameTx(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	pending := func(staff int64, code, name string) *merchant.Application {
		t.Helper()
		in := appInput(staff, code)
		in.ShopName = ptr(name)
		a, err := f.s.CreateApplication(ctx, in)
		if err != nil {
			t.Fatal(err)
		}
		if a, err = submit(ctx, f, a); err != nil {
			t.Fatal(err)
		}
		return a
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := f.db.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	a := pending(21, "CODE-TX1", "同事务店")
	plan := int64(42)
	got, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: a.GetId(), Approve: true, CommissionPlanId: &plan, CategoryIds: []int64{3, 5, 3}, Version: 1})
	if err != nil || got.GetStatus() != "approved" || got.GetShopId() == 0 {
		t.Errorf("审核通过 = %+v, %v", got, err)
	}
	if sh, err := f.s.GetShop(ctx, &merchant.ByIdReq{Id: got.GetShopId()}); err != nil || sh.GetName() != "同事务店" || sh.GetCommissionPlanId() != plan || sh.GetStatus() != "active" {
		t.Errorf("店铺 = %+v, %v", sh, err)
	}
	if n := count(`SELECT COUNT(*) FROM shop_staff st JOIN shop s ON s.id=st.shop_id WHERE s.application_id=? AND st.account_id=21 AND st.role='owner'`, a.GetId()); n != 1 {
		t.Errorf("店主 = %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM shop_category c JOIN shop s ON s.id=c.shop_id WHERE s.application_id=? AND c.category_id IN (3, 5)`, a.GetId()); n != 2 {
		t.Errorf("经营类目 = %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM shipping_template t JOIN shop s ON s.id=t.shop_id WHERE s.application_id=?`, a.GetId()); n != 1 {
		t.Errorf("默认运费模板 = %d", n)
	}
	if n := count(`SELECT COUNT(*) FROM outbox WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))='merchant.approved' AND JSON_UNQUOTE(JSON_EXTRACT(payload, '$.data.shop_id'))=?`, fmt.Sprint(got.GetShopId())); n != 1 {
		t.Errorf("merchant.approved = %d", n)
	}
	b := pending(22, "CODE-TX2", "同事务店")
	if _, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: b.GetId(), Approve: true, Version: 1}); !hasCode(err, "SHOP_NAME_EXISTS") {
		t.Errorf("同名审核通过 = %v", err)
	}
	if again, err := f.s.GetById(ctx, &merchant.ByIdReq{Id: b.GetId()}); err != nil || again.GetStatus() != "pending_review" || again.GetShopId() != 0 || again.GetVersion() != 1 {
		t.Errorf("同名回滚后申请 = %+v, %v", again, err)
	}
	if n := count(`SELECT COUNT(*) FROM outbox WHERE JSON_UNQUOTE(JSON_EXTRACT(payload, '$.event_type'))='merchant.approved'`); n != 1 {
		t.Errorf("回滚后 merchant.approved = %d", n)
	}
	reason := "店铺名已被占用，请修改"
	if rejected, err := f.s.DecideApplication(ctx, &merchant.DecideApplicationReq{ApplicationId: b.GetId(), RejectReason: &reason, Version: 1}); err != nil || rejected.GetStatus() != "rejected" {
		t.Errorf("同名申请驳回 = %+v, %v", rejected, err)
	}
}
