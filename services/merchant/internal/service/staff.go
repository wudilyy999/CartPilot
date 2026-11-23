package service

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	merchant "github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/password"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

// permissionRoles 是店铺角色的权限点，与 web/mock-server/src/store/merchant-extra.ts 的 PERMISSIONS 同序（docs/platform/02 §5）。
var permissionRoles = []struct {
	name  string
	roles []string
}{
	{"dashboard.view", []string{"owner", "operator", "service", "finance"}},
	{"messages.view", []string{"owner", "operator", "service", "finance"}},
	{"products.view", []string{"owner", "operator"}},
	{"products.edit", []string{"owner", "operator"}},
	{"inventory.view", []string{"owner", "operator"}},
	{"inventory.adjust", []string{"owner", "operator"}},
	{"orders.view", []string{"owner", "service"}},
	{"orders.ship", []string{"owner", "service"}},
	{"orders.reveal", []string{"owner", "service"}},
	{"orders.export", []string{"owner"}},
	{"aftersale.view", []string{"owner", "service"}},
	{"aftersale.decide", []string{"owner", "service"}},
	{"marketing.view", []string{"owner", "operator"}},
	{"marketing.edit", []string{"owner", "operator"}},
	{"reviews.view", []string{"owner", "operator", "service"}},
	{"reviews.reply", []string{"owner", "operator", "service"}},
	{"reviews.appeal", []string{"owner", "operator"}},
	{"finance.view", []string{"owner", "finance"}},
	{"finance.withdraw", []string{"owner", "finance"}},
	{"data.view", []string{"owner", "operator"}},
	{"shop.manage", []string{"owner"}},
	{"assistant.use", []string{"owner", "operator"}},
}

// maxLoginFailures 次密码错误后锁定 15 分钟。
const maxLoginFailures = 5

var phonePattern = regexp.MustCompile(`^1\d{10}$`)

var (
	credentialsInvalid = errs.Business("CREDENTIALS_INVALID", "账号或密码不正确")
	accountLocked      = errs.Business("ACCOUNT_LOCKED", "密码错误次数过多，请 15 分钟后再试")
	notShopStaff       = errs.New(http.StatusForbidden, "PERMISSION_DENIED", "你不是这家店铺的员工")
	notShopOwner       = errs.New(http.StatusForbidden, "PERMISSION_DENIED", "只有店主可以管理员工")
	shopTerminated     = errs.New(http.StatusForbidden, "SHOP_TERMINATED", "店铺已清退，无法进入")
	activationInvalid  = errs.Business("ACTIVATION_INVALID", "激活码不正确或已过期")
)

// frozenKeeps 是店铺冻结时除查看类（*.view）外保留的权限：进行中的订单与售后正常履约（docs/platform/06 A-MER-04）。
// 取舍：orders.export 是只读导出，保留；reviews.reply 不属于订单与售后履约，去掉；assistant.use 可能代为执行写操作，去掉。
var frozenKeeps = map[string]bool{"orders.ship": true, "orders.reveal": true, "orders.export": true, "aftersale.decide": true}

// 店主只能由入驻建店产生，邀请与改角色只能选这三种。
func invitableRole(v string) bool { return v == "operator" || v == "service" || v == "finance" }

func (s *Service) phoneDigest(phone string) string { return hex.EncodeToString(s.box.Digest(phone)) }

// CreateStaffAccount 创建可登录的员工账号（入驻申请人、演示数据）。
func (s *Service) CreateStaffAccount(ctx context.Context, req *merchant.CreateStaffAccountReq) (int64, error) {
	if !phonePattern.MatchString(req.GetPhone()) {
		return 0, errs.InvalidField("phone", "请输入 11 位手机号")
	}
	if len(req.GetPassword()) < 8 {
		return 0, errs.InvalidField("password", "密码至少 8 位")
	}
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO merchant_account (id, name, phone_digest, phone_cipher, password_hash, created_at)
VALUES (?, ?, ?, ?, ?, UTC_TIMESTAMP(3))`, id, req.GetName(), s.phoneDigest(req.GetPhone()),
		s.box.Seal(req.GetPhone(), "merchant.phone"), password.Hash(req.GetPassword(), password.Default))
	if err != nil {
		if store.IsDuplicate(err) {
			return 0, errs.Business("PHONE_ALREADY_EXISTS", "该手机号已有商家账号")
		}
		return 0, fmt.Errorf("merchant: 创建员工账号: %w", err)
	}
	return id, nil
}

// Login 手机号 + 密码登录；连续 5 次密码错误锁定 15 分钟，锁定期内正确密码也拒绝。
// 前置的锁定检查只是快速拒绝，读的是不加锁的快照；越过检查后其他请求可能已提交锁定，
// 所以成功与失败都在账号行锁内复核：已锁定则返回 ACCOUNT_LOCKED，不清除锁定、不清零也不重新计数。
func (s *Service) Login(ctx context.Context, req *merchant.LoginReq) (*merchant.StaffProfile, error) {
	var id int64
	var hash string
	var locked bool
	err := s.db.QueryRowContext(ctx, `SELECT id, password_hash, COALESCE(locked_until > UTC_TIMESTAMP(3), FALSE)
FROM merchant_account WHERE phone_digest=?`, s.phoneDigest(req.GetPhone())).Scan(&id, &hash, &locked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, credentialsInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询员工账号: %w", err)
	}
	if locked {
		return nil, accountLocked
	}
	ok, err := password.Verify(req.GetPassword(), hash)
	if err != nil {
		return nil, fmt.Errorf("merchant: 校验密码: %w", err)
	}
	if !ok {
		// 行锁串行化同一账号的并发失败计数，第 5 次失败锁定并清零计数。
		lockedNow := false
		err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
			var failed int
			var lockedByOther bool
			if err := tx.QueryRowContext(ctx, `SELECT failed_logins, COALESCE(locked_until > UTC_TIMESTAMP(3), FALSE) FROM merchant_account WHERE id=? FOR UPDATE`, id).
				Scan(&failed, &lockedByOther); err != nil {
				return err
			}
			if lockedByOther {
				lockedNow = true
				return nil
			}
			if failed+1 >= maxLoginFailures {
				lockedNow = true
				_, err := tx.ExecContext(ctx, `UPDATE merchant_account SET failed_logins=0, locked_until=UTC_TIMESTAMP(3) + INTERVAL 15 MINUTE WHERE id=?`, id)
				return err
			}
			_, err := tx.ExecContext(ctx, `UPDATE merchant_account SET failed_logins=failed_logins+1 WHERE id=?`, id)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("merchant: 记录登录失败: %w", err)
		}
		if lockedNow {
			return nil, accountLocked
		}
		return nil, credentialsInvalid
	}
	// 不用“条件 UPDATE 影响 0 行即已锁定”：MySQL 默认返回实际改动的行数，同一毫秒内两次成功登录的第二次改不动任何值，会被误判为锁定。
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(locked_until > UTC_TIMESTAMP(3), FALSE) FROM merchant_account WHERE id=? FOR UPDATE`, id).Scan(&locked); err != nil {
			return err
		}
		if locked {
			return accountLocked
		}
		_, err := tx.ExecContext(ctx, `UPDATE merchant_account SET failed_logins=0, locked_until=NULL, last_login_at=UTC_TIMESTAMP(3) WHERE id=?`, id)
		return err
	})
	if locked {
		return nil, accountLocked
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 记录登录: %w", err)
	}
	return s.GetStaff(ctx, &merchant.ByIdReq{Id: id})
}

// GetStaff 返回员工与其所属店铺（登录后、选店前使用）。
func (s *Service) GetStaff(ctx context.Context, req *merchant.ByIdReq) (*merchant.StaffProfile, error) {
	p := merchant.StaffProfile{Id: req.GetId(), Shops: []*merchant.StaffShop{}}
	err := s.db.QueryRowContext(ctx, `SELECT name FROM merchant_account WHERE id=?`, req.GetId()).Scan(&p.Name)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询员工: %w", err)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.name, s.wordmark, s.status, st.role
FROM shop_staff st JOIN shop s ON s.id=st.shop_id WHERE st.account_id=? ORDER BY st.created_at, s.id`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询员工店铺: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var sh merchant.StaffShop
		if err := rows.Scan(&sh.ShopId, &sh.Name, &sh.Wordmark, &sh.Status, &sh.Role); err != nil {
			return nil, err
		}
		p.Shops = append(p.Shops, &sh)
	}
	return &p, rows.Err()
}

// GetStaffAccess 返回员工在店铺内的当前角色与权限点；网关每个请求都读取，员工被移除、改角色或店铺状态变化后立即生效。
// 店铺冻结时只保留查看类与订单、售后履约权限，shop.status 供网关提示；店铺清退返回 SHOP_TERMINATED。
func (s *Service) GetStaffAccess(ctx context.Context, req *merchant.StaffShopReq) (*merchant.StaffAccess, error) {
	a := merchant.StaffAccess{Shop: &merchant.StaffShop{ShopId: req.GetShopId()}, Permissions: []string{}}
	err := s.db.QueryRowContext(ctx, `SELECT st.role, s.name, s.wordmark, s.status, a.name
FROM shop_staff st JOIN shop s ON s.id=st.shop_id JOIN merchant_account a ON a.id=st.account_id WHERE st.account_id=? AND st.shop_id=?`, req.GetAccountId(), req.GetShopId()).
		Scan(&a.Role, &a.Shop.Name, &a.Shop.Wordmark, &a.Shop.Status, &a.StaffName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, notShopStaff
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询员工权限: %w", err)
	}
	if a.Shop.Status == "terminated" {
		return nil, shopTerminated
	}
	a.Shop.Role = a.Role
	for _, p := range permissionRoles {
		if a.Shop.Status == "frozen" && !strings.HasSuffix(p.name, ".view") && !frozenKeeps[p.name] {
			continue
		}
		for _, r := range p.roles {
			if r == a.Role {
				a.Permissions = append(a.Permissions, p.name)
			}
		}
	}
	return &a, nil
}

// shopStaff 读取店铺员工；accountID 为 0 时返回全部，手机号解密后脱敏。q 可以是 *sql.DB 或 *sql.Tx。
func (s *Service) shopStaff(ctx context.Context, q store.Querier, shopID, accountID int64) ([]*merchant.ShopStaff, error) {
	rows, err := q.QueryContext(ctx, `SELECT st.account_id, st.role, st.created_at, a.name, a.phone_cipher, a.last_login_at
FROM shop_staff st JOIN merchant_account a ON a.id=st.account_id
WHERE st.shop_id=? AND (?=0 OR st.account_id=?) ORDER BY st.created_at, st.account_id`, shopID, accountID, accountID)
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询店铺员工: %w", err)
	}
	defer rows.Close()
	items := []*merchant.ShopStaff{}
	for rows.Next() {
		st := merchant.ShopStaff{ShopId: shopID}
		var joined time.Time
		var lastLogin sql.NullTime
		var name string
		var cipher []byte
		if err := rows.Scan(&st.AccountId, &st.Role, &joined, &name, &cipher, &lastLogin); err != nil {
			return nil, err
		}
		phone, err := s.box.Open(cipher, "merchant.phone")
		if err != nil {
			return nil, fmt.Errorf("merchant: 解密员工手机号: %w", err)
		}
		masked := pii.MaskPhone(phone)
		joinedMs := joined.UnixMilli()
		st.Name, st.PhoneMasked, st.JoinedAtMs = &name, &masked, &joinedMs
		if lastLogin.Valid {
			ms := lastLogin.Time.UnixMilli()
			st.LastLoginAtMs = &ms
		}
		items = append(items, &st)
	}
	return items, rows.Err()
}

func (s *Service) ListShopStaff(ctx context.Context, req *merchant.ListShopStaffReq) (*merchant.ListShopStaffResp, error) {
	items, err := s.shopStaff(ctx, s.db, req.GetShopId(), 0)
	if err != nil {
		return nil, err
	}
	return &merchant.ListShopStaffResp{Items: items}, nil
}

// InviteStaff 按手机号邀请员工。账号不存在时创建未激活账号（没有密码，不能登录），
// 未激活账号每次被邀请都生成新的一次性激活码（明文只在本次响应中返回，库里存内容指纹，72 小时有效，旧码作废），
// 已在本店的未激活员工按本次邀请设置角色，相当于重新发送邀请；已设置密码的账号不发激活码，已是本店员工返回冲突。
func (s *Service) InviteStaff(ctx context.Context, req *merchant.InviteStaffReq) (*merchant.ShopStaff, error) {
	if req.GetOperatorAccountId() <= 0 {
		return nil, notShopOwner
	}
	if !phonePattern.MatchString(req.GetPhone()) {
		return nil, errs.InvalidField("phone", "请输入 11 位手机号")
	}
	if !invitableRole(req.GetRole()) {
		return nil, errs.InvalidField("role", "请选择角色（不能邀请店主）")
	}
	name := strings.TrimSpace(req.GetName())
	if name == "" || utf8.RuneCountInString(name) > 20 {
		return nil, errs.InvalidField("name", "姓名为 1–20 字")
	}
	digest := s.phoneDigest(req.GetPhone())
	var staff *merchant.ShopStaff
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var accountID int64
		var activated bool
		// 锁账号行：同一账号的并发邀请与激活串行，最后生成的激活码才是有效的那一个。
		err := tx.QueryRowContext(ctx, `SELECT id, password_hash<>'' FROM merchant_account WHERE phone_digest=? FOR UPDATE`, digest).Scan(&accountID, &activated)
		if errors.Is(err, sql.ErrNoRows) {
			if accountID, err = s.ids.Next(); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO merchant_account (id, name, phone_digest, phone_cipher, password_hash, created_at)
VALUES (?, ?, ?, ?, '', UTC_TIMESTAMP(3))`, accountID, name, digest, s.box.Seal(req.GetPhone(), "merchant.phone"))
		}
		if err != nil {
			return err
		}
		currentRole, err := lockStaffPair(ctx, tx, req.GetShopId(), req.GetOperatorAccountId(), accountID)
		switch {
		case errs.Is(err, errs.NotFound):
			_, err = tx.ExecContext(ctx, `INSERT INTO shop_staff (shop_id, account_id, role, created_at) VALUES (?, ?, ?, UTC_TIMESTAMP(3))`,
				req.GetShopId(), accountID, req.GetRole())
		case err != nil:
			return err
		case currentRole == "owner":
			return errs.Business("CANNOT_CHANGE_OWNER", "不能修改店主的角色")
		default:
			if activated {
				return errs.New(http.StatusConflict, "CONFLICT", "这位员工已经在店铺中")
			}
			_, err = tx.ExecContext(ctx, `UPDATE shop_staff SET role=? WHERE shop_id=? AND account_id=?`, req.GetRole(), req.GetShopId(), accountID)
		}
		if err != nil {
			return err
		}
		var code string
		if !activated {
			code = rand.Text()
			if _, err := tx.ExecContext(ctx, `UPDATE merchant_account SET activation_digest=?, activation_expires_at=UTC_TIMESTAMP(3) + INTERVAL 72 HOUR WHERE id=?`,
				hex.EncodeToString(s.box.Digest(code)), accountID); err != nil {
				return err
			}
		}
		items, err := s.shopStaff(ctx, tx, req.GetShopId(), accountID)
		if err != nil {
			return err
		}
		staff = items[0]
		if code != "" {
			staff.ActivationCode = &code
		}
		return nil
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 邀请员工: %w", err)
	}
	return staff, nil
}

// ActivateStaff 员工用邀请时收到的激活码设置密码：激活码用一次即清空；设置新密码同时清除登录失败计数与锁定
// （锁定是为了挡住猜密码，持有激活码的人重新设置了密码，旧的失败记录不再有意义）。
func (s *Service) ActivateStaff(ctx context.Context, req *merchant.ActivateStaffReq) (*merchant.Empty, error) {
	if len(req.GetPassword()) < 8 {
		return nil, errs.InvalidField("password", "密码至少 8 位")
	}
	hash := password.Hash(req.GetPassword(), password.Default)
	want := hex.EncodeToString(s.box.Digest(req.GetCode()))
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var id int64
		var stored sql.NullString
		var valid bool
		err := tx.QueryRowContext(ctx, `SELECT id, activation_digest, COALESCE(activation_expires_at > UTC_TIMESTAMP(3), FALSE)
FROM merchant_account WHERE phone_digest=? FOR UPDATE`, s.phoneDigest(req.GetPhone())).Scan(&id, &stored, &valid)
		if errors.Is(err, sql.ErrNoRows) {
			return activationInvalid
		}
		if err != nil {
			return err
		}
		if !stored.Valid || !valid || subtle.ConstantTimeCompare([]byte(stored.String), []byte(want)) != 1 {
			return activationInvalid
		}
		_, err = tx.ExecContext(ctx, `UPDATE merchant_account SET password_hash=?, activation_digest=NULL, activation_expires_at=NULL, failed_logins=0, locked_until=NULL WHERE id=?`, hash, id)
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 激活员工账号: %w", err)
	}
	return &merchant.Empty{}, nil
}

// lockStaffPair 在事务内锁定操作人与目标员工两行，复核操作人仍是本店店主，返回目标角色；目标不是本店员工返回 NOT_FOUND。
// 两行按主键 (shop_id, account_id) 升序加锁，两名店主同时操作对方时不会死锁，后到的一方等前者提交后读到最新角色。
func lockStaffPair(ctx context.Context, tx *sql.Tx, shopID, operatorID, accountID int64) (string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account_id, role FROM shop_staff WHERE shop_id=? AND account_id IN (?, ?) ORDER BY account_id FOR UPDATE`,
		shopID, operatorID, accountID)
	if err != nil {
		return "", err
	}
	roles := map[int64]string{}
	for rows.Next() {
		var id int64
		var role string
		if err := rows.Scan(&id, &role); err != nil {
			rows.Close()
			return "", err
		}
		roles[id] = role
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", err
	}
	if roles[operatorID] != "owner" {
		return "", notShopOwner
	}
	target, ok := roles[accountID]
	if !ok {
		return "", errs.NotFound
	}
	return target, nil
}

// SetStaffRole 修改店铺员工角色：操作人须是本店店主且不能修改自己，店主的角色不能修改。
func (s *Service) SetStaffRole(ctx context.Context, req *merchant.SetStaffRoleReq) (*merchant.ShopStaff, error) {
	if req.GetAccountId() == req.GetOperatorAccountId() {
		return nil, errs.Business("CANNOT_CHANGE_SELF", "不能修改自己的角色")
	}
	if !invitableRole(req.GetRole()) {
		return nil, errs.InvalidField("role", "请选择角色")
	}
	var staff *merchant.ShopStaff
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		current, err := lockStaffPair(ctx, tx, req.GetShopId(), req.GetOperatorAccountId(), req.GetAccountId())
		if err != nil {
			return err
		}
		if current == "owner" {
			return errs.Business("CANNOT_CHANGE_OWNER", "不能修改店主的角色")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE shop_staff SET role=? WHERE shop_id=? AND account_id=?`,
			req.GetRole(), req.GetShopId(), req.GetAccountId()); err != nil {
			return err
		}
		items, err := s.shopStaff(ctx, tx, req.GetShopId(), req.GetAccountId())
		if err != nil {
			return err
		}
		staff = items[0]
		return nil
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 修改员工角色: %w", err)
	}
	return staff, nil
}

// RemoveStaff 移除店铺员工：操作人须是本店店主且不能移除自己，店主不能被移除。账号本身保留（可能还属于其他店铺）。
func (s *Service) RemoveStaff(ctx context.Context, req *merchant.RemoveStaffReq) (*merchant.Empty, error) {
	if req.GetAccountId() == req.GetOperatorAccountId() {
		return nil, errs.Business("CANNOT_REMOVE_SELF", "店主不能移除自己")
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		current, err := lockStaffPair(ctx, tx, req.GetShopId(), req.GetOperatorAccountId(), req.GetAccountId())
		if err != nil {
			return err
		}
		if current == "owner" {
			return errs.Business("CANNOT_REMOVE_OWNER", "店主不能被移除")
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM shop_staff WHERE shop_id=? AND account_id=?`, req.GetShopId(), req.GetAccountId())
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 移除员工: %w", err)
	}
	return &merchant.Empty{}, nil
}
