package service

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"

	merchant "github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func hasCode(err error, code string) bool {
	e, ok := errs.As(err)
	return ok && e.Code == code
}

// ownerOf 返回店铺店主账号（建店时由申请人自动成为店主）。
func (f *fixture) ownerOf(t *testing.T, shopID int64) int64 {
	t.Helper()
	var id int64
	if err := f.db.QueryRow(`SELECT account_id FROM shop_staff WHERE shop_id=? AND role='owner'`, shopID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// 登录：错误密码计数，第 5 次锁定，锁定期内正确密码也拒绝；成功返回所属店铺与角色。
func TestLoginLockAndShops(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13800000001", Password: "voyacart1", Name: ptr("周屿")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13800000001", Password: "voyacart1"}); !hasCode(err, "PHONE_ALREADY_EXISTS") {
		t.Fatalf("重复手机号 = %v", err)
	}
	var stored string
	if err := f.db.QueryRow(`SELECT phone_digest FROM merchant_account WHERE id=?`, id).Scan(&stored); err != nil || len(stored) != 64 || stored == "13800000001" {
		t.Fatalf("手机号应只存内容指纹 = %q, %v", stored, err)
	}
	shopID := f.approvedShop(t, "登录店", "CODE-LOGIN")
	if _, err := f.s.AddShopStaff(ctx, &merchant.AddShopStaffReq{ShopId: shopID, AccountId: id, Role: "operator"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13900000000", Password: "voyacart1"}); !hasCode(err, "CREDENTIALS_INVALID") {
		t.Fatalf("未注册手机号 = %v", err)
	}
	profile, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "voyacart1"})
	if err != nil || profile.GetName() != "周屿" || len(profile.GetShops()) != 1 || profile.GetShops()[0].GetRole() != "operator" ||
		profile.GetShops()[0].GetName() != "登录店" || profile.GetShops()[0].GetWordmark() != "登" {
		t.Fatalf("登录 = %+v, %v", profile, err)
	}
	for i := 1; i <= 4; i++ {
		if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "wrong-pass"}); !hasCode(err, "CREDENTIALS_INVALID") {
			t.Fatalf("第 %d 次错误 = %v", i, err)
		}
	}
	if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "wrong-pass"}); !hasCode(err, "ACCOUNT_LOCKED") {
		t.Fatalf("第 5 次错误应锁定 = %v", err)
	}
	if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "voyacart1"}); !hasCode(err, "ACCOUNT_LOCKED") {
		t.Fatalf("锁定期内正确密码 = %v", err)
	}
	// 锁定到期后可再登录，计数已清零。
	if _, err := f.db.Exec(`UPDATE merchant_account SET locked_until=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND WHERE id=?`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "voyacart1"}); err != nil {
		t.Fatalf("锁定到期后登录 = %v", err)
	}
	var failed int
	if err := f.db.QueryRow(`SELECT failed_logins FROM merchant_account WHERE id=?`, id).Scan(&failed); err != nil || failed != 0 {
		t.Fatalf("失败计数 = %d, %v", failed, err)
	}
}

// 前置的锁定检查读的是不加锁的快照：请求越过检查后，另一个请求的第 5 次失败才提交锁定。
// 此后正确密码不能清除锁定而登录成功，错误密码也不能在锁定期间重新计数。
// 用一个持有账号行锁的事务模拟“第 5 次失败尚未提交”，等 Login 在该行上排队（说明已越过前置检查）再提交锁定。
func TestLoginRacingLockout(t *testing.T) {
	for _, c := range []struct{ name, password string }{{"正确密码", "voyacart1"}, {"错误密码", "wrong-pass"}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			id, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13800000001", Password: "voyacart1"})
			if err != nil {
				t.Fatal(err)
			}
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, `SELECT id FROM merchant_account WHERE id=? FOR UPDATE`, id); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				_, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: c.password})
				done <- err
			}()
			for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				var waiting int
				// performance_schema.data_locks 不缓存（information_schema.innodb_trx 连续读取间隔不足 0.1 秒时不会刷新），并限定本测试库。
				if err := f.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM performance_schema.data_locks
WHERE OBJECT_SCHEMA=DATABASE() AND OBJECT_NAME='merchant_account' AND LOCK_STATUS='WAITING'`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				if waiting > 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("Login 没有在账号行上排队")
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE merchant_account SET failed_logins=0, locked_until=UTC_TIMESTAMP(3) + INTERVAL 15 MINUTE WHERE id=?`, id); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !hasCode(err, "ACCOUNT_LOCKED") {
				t.Errorf("锁定提交后的登录 = %v，应为 ACCOUNT_LOCKED", err)
			}
			var locked bool
			var failed int
			if err := f.db.QueryRow(`SELECT COALESCE(locked_until > UTC_TIMESTAMP(3), FALSE), failed_logins FROM merchant_account WHERE id=?`, id).Scan(&locked, &failed); err != nil || !locked || failed != 0 {
				t.Errorf("锁定状态 = %v, 失败计数 = %d, %v", locked, failed, err)
			}
		})
	}
}

// 并发突发的错误密码全部越过前置检查：锁定之后到达的失败不能清零重新计数，整批最多 4 次得到“账号或密码不正确”。
func TestLoginBurstCannotResetLockout(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	id, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13800000001", Password: "voyacart1"})
	if err != nil {
		t.Fatal(err)
	}
	const burst = 12
	results := make(chan error, burst)
	var wg sync.WaitGroup
	for range burst {
		wg.Go(func() {
			_, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000001", Password: "wrong-pass"})
			results <- err
		})
	}
	wg.Wait()
	close(results)
	invalid := 0
	for err := range results {
		switch {
		case hasCode(err, "CREDENTIALS_INVALID"):
			invalid++
		case !hasCode(err, "ACCOUNT_LOCKED"):
			t.Fatalf("突发登录 = %v", err)
		}
	}
	if invalid != maxLoginFailures-1 {
		t.Errorf("密码错误应答 %d 次，应为 %d 次（其余锁定）", invalid, maxLoginFailures-1)
	}
	var locked bool
	var failed int
	if err := f.db.QueryRow(`SELECT COALESCE(locked_until > UTC_TIMESTAMP(3), FALSE), failed_logins FROM merchant_account WHERE id=?`, id).Scan(&locked, &failed); err != nil || !locked || failed != 0 {
		t.Errorf("锁定状态 = %v, 失败计数 = %d, %v", locked, failed, err)
	}
}

// 权限点按角色给出，与 mock 的 /me 一致；非本店员工拒绝。
func TestStaffAccessPermissions(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "权限店", "CODE-PERM")
	owner := f.ownerOf(t, shopID)
	access, err := f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: owner, ShopId: shopID})
	if err != nil || access.GetRole() != "owner" || len(access.GetPermissions()) != len(permissionRoles) || access.GetShop().GetStatus() != "active" {
		t.Fatalf("店主权限 = %+v, %v", access, err)
	}
	staff, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13800000004", Name: "何嘉", Role: "finance"})
	if err != nil {
		t.Fatal(err)
	}
	access, err = f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: staff.GetAccountId(), ShopId: shopID})
	want := []string{"dashboard.view", "messages.view", "finance.view", "finance.withdraw"}
	if err != nil || !reflect.DeepEqual(access.GetPermissions(), want) || access.GetStaffName() != "何嘉" {
		t.Fatalf("财务权限 = %+v, %v", access, err)
	}
	other := f.approvedShop(t, "他店", "CODE-OTHER")
	if _, err := f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: staff.GetAccountId(), ShopId: other}); !hasCode(err, "PERMISSION_DENIED") {
		t.Fatalf("非本店员工 = %v", err)
	}
}

func TestStaffInviteProtectsExistingOwner(t *testing.T) {
	fixture := newFixture(t)
	ctx := context.Background()
	shopID := fixture.approvedShop(t, "旧版员工角色", "CODE-STAFF-LEGACY")
	request := &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: fixture.ownerOf(t, shopID), Phone: "13612340001", Name: "旧版员工", Role: "operator"}
	invited, err := fixture.s.InviteStaff(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	unauthorized := &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: invited.GetAccountId(), Phone: request.GetPhone(), Name: request.GetName(), Role: "finance"}
	if _, err := fixture.s.InviteStaff(ctx, unauthorized); !hasCode(err, "PERMISSION_DENIED") {
		t.Fatalf("员工重邀 = %v", err)
	}
	otherShop := fixture.approvedShop(t, "其他店铺", "CODE-STAFF-OTHER-OWNER")
	unauthorized.OperatorAccountId = fixture.ownerOf(t, otherShop)
	if _, err := fixture.s.InviteStaff(ctx, unauthorized); !hasCode(err, "PERMISSION_DENIED") {
		t.Fatalf("他店店主重邀 = %v", err)
	}
	if _, err := fixture.db.Exec("UPDATE shop_staff SET role='owner' WHERE shop_id=? AND account_id=?", shopID, invited.GetAccountId()); err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.s.InviteStaff(ctx, request); !hasCode(err, "CANNOT_CHANGE_OWNER") {
		t.Fatalf("重邀旧版店主 = %v", err)
	}
}

// 员工邀请、改角色、移除：店主不能改/移除自己；已在店铺返回冲突；他店员工不可操作。
func TestStaffInviteRoleRemove(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "员工店", "CODE-STAFF")
	owner := f.ownerOf(t, shopID)
	if _, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13800000002", Name: "林禾", Role: "owner"}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("邀请店主 = %v", err)
	}
	invited, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13800000002", Name: "林禾", Role: "operator"})
	if err != nil || invited.GetPhoneMasked() != "138****0002" || invited.GetName() != "林禾" || invited.GetJoinedAtMs() == 0 || invited.LastLoginAtMs != nil {
		t.Fatalf("邀请 = %+v, %v", invited, err)
	}
	// 未激活员工再次邀请：重新生成激活码并按本次邀请设置角色。
	if again, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13800000002", Name: "林禾", Role: "service"}); err != nil ||
		again.GetActivationCode() == "" || again.GetActivationCode() == invited.GetActivationCode() || again.GetRole() != "service" {
		t.Fatalf("重复邀请未激活员工 = %+v, %v", again, err)
	}
	// 被邀请账号尚未设置密码，不能登录。
	if _, err := f.s.Login(ctx, &merchant.LoginReq{Phone: "13800000002", Password: ""}); !hasCode(err, "CREDENTIALS_INVALID") {
		t.Fatalf("无密码账号登录 = %v", err)
	}
	if _, err := f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: shopID, OperatorAccountId: owner, AccountId: owner, Role: "service"}); !hasCode(err, "CANNOT_CHANGE_SELF") {
		t.Fatalf("改自己角色 = %v", err)
	}
	changed, err := f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: shopID, OperatorAccountId: owner, AccountId: invited.GetAccountId(), Role: "finance"})
	if err != nil || changed.GetRole() != "finance" {
		t.Fatalf("改角色 = %+v, %v", changed, err)
	}
	other := f.approvedShop(t, "员工他店", "CODE-STAFF2")
	if _, err := f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: other, OperatorAccountId: f.ownerOf(t, other), AccountId: invited.GetAccountId(), Role: "service"}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店改角色 = %v", err)
	}
	if _, err := f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: other, OperatorAccountId: f.ownerOf(t, other), AccountId: invited.GetAccountId()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店移除 = %v", err)
	}
	if _, err := f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: shopID, OperatorAccountId: owner, AccountId: owner}); !hasCode(err, "CANNOT_REMOVE_SELF") {
		t.Fatalf("移除自己 = %v", err)
	}
	if _, err := f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: shopID, OperatorAccountId: owner, AccountId: invited.GetAccountId()}); err != nil {
		t.Fatal(err)
	}
	list, err := f.s.ListShopStaff(ctx, &merchant.ListShopStaffReq{ShopId: shopID})
	if err != nil || len(list.GetItems()) != 1 || list.GetItems()[0].GetAccountId() != owner {
		t.Fatalf("移除后员工 = %+v, %v", list, err)
	}
	if _, err := f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: invited.GetAccountId(), ShopId: shopID}); !hasCode(err, "PERMISSION_DENIED") {
		t.Fatalf("移除后权限 = %v", err)
	}
}

// 店铺资料：改名进入待审核且重名拒绝；简介立即生效。
func TestShopProfileRename(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "资料店", "CODE-PROF")
	f.approvedShop(t, "已占用", "CODE-PROF2")
	if _, err := f.s.UpdateShopProfile(ctx, &merchant.UpdateShopProfileReq{ShopId: shopID, Name: "已占用", Intro: "简介"}); !hasCode(err, "SHOP_NAME_TAKEN") {
		t.Fatalf("重名 = %v", err)
	}
	p, err := f.s.UpdateShopProfile(ctx, &merchant.UpdateShopProfileReq{ShopId: shopID, Name: "新店名", Intro: "新的简介"})
	if err != nil || p.GetName() != "资料店" || p.GetPendingName() != "新店名" || p.GetIntro() != "新的简介" || p.GetOpenedAtMs() == 0 {
		t.Fatalf("改名 = %+v, %v", p, err)
	}
	p, err = f.s.UpdateShopProfile(ctx, &merchant.UpdateShopProfileReq{ShopId: shopID, Name: "资料店", Intro: "又改简介"})
	if err != nil || p.PendingName != nil {
		t.Fatalf("改回原名应清除待审核 = %+v, %v", p, err)
	}
}

// 退货地址：首个自动默认、设默认清除其他、默认不可删、上限 10、跨店归属。
func TestReturnAddressRules(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "地址店", "CODE-ADDR")
	other := f.approvedShop(t, "地址他店", "CODE-ADDR2")
	in := func(id int64, def bool) *merchant.SaveReturnAddressReq {
		r := &merchant.SaveReturnAddressReq{ShopId: shopID, Receiver: "售后中心", Phone: "021-60001234", Region: "上海市 闵行区", Detail: "申长路 988 号", IsDefault: def}
		if id != 0 {
			r.Id = &id
		}
		return r
	}
	first, err := f.s.SaveReturnAddress(ctx, in(0, false))
	if err != nil || !first.GetIsDefault() {
		t.Fatalf("首个地址应为默认 = %+v, %v", first, err)
	}
	second, err := f.s.SaveReturnAddress(ctx, in(0, true))
	if err != nil || !second.GetIsDefault() {
		t.Fatalf("第二个设默认 = %+v, %v", second, err)
	}
	list, err := f.s.ListReturnAddresses(ctx, &merchant.ByIdReq{Id: shopID})
	if err != nil || len(list.GetItems()) != 2 || list.GetItems()[0].GetIsDefault() || !list.GetItems()[1].GetIsDefault() {
		t.Fatalf("默认唯一 = %+v, %v", list, err)
	}
	if _, err := f.s.DeleteReturnAddress(ctx, &merchant.ShopItemReq{ShopId: shopID, Id: second.GetId()}); !hasCode(err, "DEFAULT_ADDRESS") {
		t.Fatalf("删除默认 = %v", err)
	}
	cross := in(first.GetId(), false)
	cross.ShopId = other
	if _, err := f.s.SaveReturnAddress(ctx, cross); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店修改 = %v", err)
	}
	if _, err := f.s.DeleteReturnAddress(ctx, &merchant.ShopItemReq{ShopId: other, Id: first.GetId()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店删除 = %v", err)
	}
	if _, err := f.s.DeleteReturnAddress(ctx, &merchant.ShopItemReq{ShopId: shopID, Id: first.GetId()}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		if _, err := f.s.SaveReturnAddress(ctx, in(0, false)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.SaveReturnAddress(ctx, in(0, false)); !hasCode(err, "LIMIT_REACHED") {
		t.Fatalf("超过 10 个 = %v", err)
	}
	if _, err := f.s.SaveReturnAddress(ctx, &merchant.SaveReturnAddressReq{ShopId: shopID, Receiver: " ", Phone: "1", Region: "r", Detail: "d"}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Fatalf("空收件人 = %v", err)
	}
}

// 运费模板按店铺归属：他店不能更新、删除；列表只含本店。
func TestShippingTemplateOwnership(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "模板店", "CODE-TPL")
	other := f.approvedShop(t, "模板他店", "CODE-TPL2")
	list, err := f.s.ListShippingTemplates(ctx, &merchant.ByIdReq{Id: shopID})
	if err != nil || len(list.GetItems()) != 1 || list.GetItems()[0].GetInput().GetName() != "默认运费模板" {
		t.Fatalf("默认模板 = %+v, %v", list, err)
	}
	tpl := list.GetItems()[0]
	in := &merchant.ShippingTemplateInput{ShopId: other, Name: ptr("偷改"), ChargeBy: "weight", Rules: tpl.GetInput().GetRules(), ExcludedRegions: "[]"}
	if _, err := f.s.SaveShippingTemplate(ctx, &merchant.SaveShippingTemplateReq{Id: ptr(tpl.GetId()), Input: in}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店更新 = %v", err)
	}
	if _, err := f.s.DeleteShippingTemplate(ctx, &merchant.ShopItemReq{ShopId: other, Id: tpl.GetId()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他店删除 = %v", err)
	}
	if _, err := f.s.DeleteShippingTemplate(ctx, &merchant.ShopItemReq{ShopId: shopID, Id: tpl.GetId()}); err != nil {
		t.Fatal(err)
	}
	if list, err = f.s.ListShippingTemplates(ctx, &merchant.ByIdReq{Id: shopID}); err != nil || len(list.GetItems()) != 0 {
		t.Fatalf("删除后 = %+v, %v", list, err)
	}
}

// 入驻提交：资料不全返回字段级错误；他人不能提交。
func TestSubmitApplicationRequiresFields(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	in := appInput(51, "CODE-MISS")
	in.ShopName, in.CategoryIds, in.LicenseImages = nil, nil, nil
	a, err := f.s.CreateApplication(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.CreateApplication(ctx, appInput(51, "CODE-MISS2")); !hasCode(err, "CONFLICT") {
		t.Fatalf("同一申请人第二份申请 = %v", err)
	}
	_, err = submit(ctx, f, a)
	e, ok := errs.As(err)
	if !ok || e.Code != "INVALID_ARGUMENT" || len(e.Details["fields"].(map[string]string)) != 3 {
		t.Fatalf("资料不全 = %v", err)
	}
	if _, err := f.s.SubmitApplication(ctx, &merchant.SubmitApplicationReq{Id: a.GetId(), ApplicantStaffId: 52, Version: a.GetVersion()}); !errs.Is(err, errs.NotFound) {
		t.Fatalf("他人提交 = %v", err)
	}
}

// 店铺冻结后员工只保留查看与订单、售后履约权限，响应带店铺状态；清退后拒绝进入店铺。
func TestStaffAccessByShopStatus(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "冻结店", "CODE-FROZEN")
	owner := f.ownerOf(t, shopID)
	if _, err := f.s.SetShopStatus(ctx, &merchant.SetShopStatusReq{Id: shopID, Status: "frozen"}); err != nil {
		t.Fatal(err)
	}
	access, err := f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: owner, ShopId: shopID})
	want := []string{"dashboard.view", "messages.view", "products.view", "inventory.view", "orders.view", "orders.ship", "orders.reveal", "orders.export",
		"aftersale.view", "aftersale.decide", "marketing.view", "reviews.view", "finance.view", "data.view"}
	if err != nil || access.GetShop().GetStatus() != "frozen" || !reflect.DeepEqual(access.GetPermissions(), want) {
		t.Errorf("冻结店铺的店主权限 = %v, %v", access.GetPermissions(), err)
	}
	if _, err := f.db.Exec(`UPDATE shop SET status='terminated' WHERE id=?`, shopID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.GetStaffAccess(ctx, &merchant.StaffShopReq{AccountId: owner, ShopId: shopID}); !hasCode(err, "SHOP_TERMINATED") {
		t.Errorf("清退店铺的员工权限 = %v", err)
	}
}

// 店主只在建店时产生：不能经 AddShopStaff 添加；店主不能被改角色或移除；操作人必须仍是本店店主。
// 两名店主并发移除对方时，店铺不能变成无主。
func TestStaffOwnerProtection(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "店主店", "CODE-OWNER")
	owner := f.ownerOf(t, shopID)
	second, err := f.s.CreateStaffAccount(ctx, &merchant.CreateStaffAccountReq{Phone: "13700000001", Password: "voyacart1", Name: ptr("二店主")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.AddShopStaff(ctx, &merchant.AddShopStaffReq{ShopId: shopID, AccountId: second, Role: "owner"}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Errorf("添加第二名店主 = %v", err)
	}
	// 历史数据里可能已有两名店主，直接写库模拟。
	if _, err := f.db.Exec(`INSERT INTO shop_staff (shop_id, account_id, role, created_at) VALUES (?, ?, 'owner', UTC_TIMESTAMP(3)) ON DUPLICATE KEY UPDATE role='owner'`, shopID, second); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: shopID, OperatorAccountId: owner, AccountId: second, Role: "operator"}); !hasCode(err, "CANNOT_CHANGE_OWNER") {
		t.Errorf("降级另一名店主 = %v", err)
	}
	var wg sync.WaitGroup
	errsOf := make([]error, 2)
	for i, pair := range [][2]int64{{owner, second}, {second, owner}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errsOf[i] = f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: shopID, OperatorAccountId: pair[0], AccountId: pair[1]})
		}()
	}
	wg.Wait()
	for i, err := range errsOf {
		if !hasCode(err, "CANNOT_REMOVE_OWNER") {
			t.Errorf("第 %d 名店主移除对方 = %v", i, err)
		}
	}
	var owners int
	if err := f.db.QueryRow(`SELECT COUNT(*) FROM shop_staff WHERE shop_id=? AND role='owner'`, shopID).Scan(&owners); err != nil || owners == 0 {
		t.Errorf("店主数 = %d, %v", owners, err)
	}
	operator, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13700000002", Name: "运营", Role: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	service, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: "13700000003", Name: "客服", Role: "service"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: shopID, OperatorAccountId: operator.GetAccountId(), AccountId: service.GetAccountId()}); !hasCode(err, "PERMISSION_DENIED") {
		t.Errorf("非店主移除员工 = %v", err)
	}
	if _, err := f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: shopID, OperatorAccountId: operator.GetAccountId(), AccountId: service.GetAccountId(), Role: "finance"}); !hasCode(err, "PERMISSION_DENIED") {
		t.Errorf("非店主改角色 = %v", err)
	}
}

// 改角色与移除员工并发：目标在改角色读取后被移除，改角色返回 NOT_FOUND，不会越界崩溃。
func TestSetStaffRoleRacingRemove(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopID := f.approvedShop(t, "并发店", "CODE-RACE")
	owner := f.ownerOf(t, shopID)
	for i := range 20 {
		staff, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopID, OperatorAccountId: owner, Phone: fmt.Sprintf("136%08d", i), Name: "员工", Role: "operator"})
		if err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var roleErr, removeErr error
		var panicked any
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer func() { panicked = recover() }()
			_, roleErr = f.s.SetStaffRole(ctx, &merchant.SetStaffRoleReq{ShopId: shopID, OperatorAccountId: owner, AccountId: staff.GetAccountId(), Role: "service"})
		}()
		go func() {
			defer wg.Done()
			_, removeErr = f.s.RemoveStaff(ctx, &merchant.RemoveStaffReq{ShopId: shopID, OperatorAccountId: owner, AccountId: staff.GetAccountId()})
		}()
		wg.Wait()
		if panicked != nil {
			t.Fatalf("第 %d 轮改角色崩溃: %v", i, panicked)
		}
		if removeErr != nil || (roleErr != nil && !errs.Is(roleErr, errs.NotFound)) {
			t.Fatalf("第 %d 轮 改角色 = %v，移除 = %v", i, roleErr, removeErr)
		}
	}
}

// 邀请新手机号返回一次性激活码（库里只存内容指纹），员工用激活码设置密码后可以登录；激活码 72 小时有效、用一次作废；
// 再次邀请未激活账号生成新码、旧码作废；激活清除登录锁定；已设置密码的账号不发激活码。
func TestStaffActivation(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	shopA := f.approvedShop(t, "激活店A", "CODE-ACT-A")
	shopB := f.approvedShop(t, "激活店B", "CODE-ACT-B")
	shopC := f.approvedShop(t, "激活店C", "CODE-ACT-C")
	const phone = "13500000001"
	invited, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopA, OperatorAccountId: f.ownerOf(t, shopA), Phone: phone, Name: "新员工", Role: "service"})
	if err != nil || len(invited.GetActivationCode()) < 16 {
		t.Fatalf("邀请 = %+v, %v", invited, err)
	}
	first := invited.GetActivationCode()
	var stored string
	var hours int
	if err := f.db.QueryRow(`SELECT activation_digest, TIMESTAMPDIFF(HOUR, UTC_TIMESTAMP(3), activation_expires_at) FROM merchant_account WHERE id=?`, invited.GetAccountId()).
		Scan(&stored, &hours); err != nil || stored == first || len(stored) != 64 || hours < 71 || hours > 72 {
		t.Fatalf("库中激活码 = %q %d, %v", stored, hours, err)
	}
	list, err := f.s.ListShopStaff(ctx, &merchant.ListShopStaffReq{ShopId: shopA})
	if err != nil || list.GetItems()[1].ActivationCode != nil {
		t.Fatalf("员工列表不应带激活码 = %+v, %v", list, err)
	}
	// 未激活账号被猜密码锁定。
	for range maxLoginFailures {
		_, err = f.s.Login(ctx, &merchant.LoginReq{Phone: phone, Password: "guess-1234"})
	}
	if !hasCode(err, "ACCOUNT_LOCKED") {
		t.Fatalf("锁定 = %v", err)
	}
	// 另一家店再次邀请：生成新码，旧码作废。
	again, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopB, OperatorAccountId: f.ownerOf(t, shopB), Phone: phone, Name: "新员工", Role: "operator"})
	if err != nil || again.GetActivationCode() == "" || again.GetActivationCode() == first {
		t.Fatalf("再次邀请 = %+v, %v", again, err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: phone, Code: first, Password: "newpass123"}); !hasCode(err, "ACTIVATION_INVALID") {
		t.Errorf("旧激活码 = %v", err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: phone, Code: again.GetActivationCode(), Password: "short"}); !hasCode(err, "INVALID_ARGUMENT") {
		t.Errorf("短密码 = %v", err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: phone, Code: again.GetActivationCode(), Password: "newpass123"}); err != nil {
		t.Fatalf("激活 = %v", err)
	}
	profile, err := f.s.Login(ctx, &merchant.LoginReq{Phone: phone, Password: "newpass123"})
	if err != nil || len(profile.GetShops()) != 2 {
		t.Fatalf("激活后登录 = %+v, %v", profile, err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: phone, Code: again.GetActivationCode(), Password: "other-pass1"}); !hasCode(err, "ACTIVATION_INVALID") {
		t.Errorf("激活码重复使用 = %v", err)
	}
	// 已设置密码的账号：加入新店不发激活码，已在店铺返回冲突。
	joined, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopC, OperatorAccountId: f.ownerOf(t, shopC), Phone: phone, Name: "新员工", Role: "finance"})
	if err != nil || joined.ActivationCode != nil {
		t.Errorf("已激活账号加入新店 = %+v, %v", joined, err)
	}
	if _, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopA, OperatorAccountId: f.ownerOf(t, shopA), Phone: phone, Name: "新员工", Role: "operator"}); !hasCode(err, "CONFLICT") {
		t.Errorf("已激活员工重复邀请 = %v", err)
	}
	// 过期的激活码不能使用；同一店铺再次邀请未激活员工会重新生成激活码并按本次邀请设置角色。
	expired, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopA, OperatorAccountId: f.ownerOf(t, shopA), Phone: "13500000002", Name: "过期", Role: "service"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`UPDATE merchant_account SET activation_expires_at=UTC_TIMESTAMP(3) - INTERVAL 1 SECOND WHERE id=?`, expired.GetAccountId()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: "13500000002", Code: expired.GetActivationCode(), Password: "newpass123"}); !hasCode(err, "ACTIVATION_INVALID") {
		t.Errorf("过期激活码 = %v", err)
	}
	resent, err := f.s.InviteStaff(ctx, &merchant.InviteStaffReq{ShopId: shopA, OperatorAccountId: f.ownerOf(t, shopA), Phone: "13500000002", Name: "过期", Role: "finance"})
	if err != nil || resent.GetActivationCode() == "" || resent.GetRole() != "finance" {
		t.Fatalf("重新邀请未激活员工 = %+v, %v", resent, err)
	}
	if _, err := f.s.ActivateStaff(ctx, &merchant.ActivateStaffReq{Phone: "13500000002", Code: resent.GetActivationCode(), Password: "newpass123"}); err != nil {
		t.Errorf("重新邀请后激活 = %v", err)
	}
}

// 迁移 0004 可以回滚并重新升级。
func TestStaffActivationMigrationDown(t *testing.T) {
	f := newFixture(t)
	for _, file := range []string{"0004_staff_activation.down.sql", "0004_staff_activation.up.sql"} {
		b, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(string(b)); err != nil {
			t.Fatalf("执行 %s: %v", file, err)
		}
	}
}
