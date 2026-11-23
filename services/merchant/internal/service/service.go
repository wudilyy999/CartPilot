// Package service 实现 merchant 服务的入驻、店铺与店铺配置子域（docs/platform/05 §1-3、09 §2）。
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	merchant "github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/go-sql-driver/mysql"
)

type Service struct {
	db     *sql.DB
	ids    *idgen.Generator
	events *outbox.Writer
	box    *pii.Box // 员工手机号的内容指纹与加密
}

func New(db *sql.DB, ids *idgen.Generator, box *pii.Box) *Service {
	return &Service{db: db, ids: ids, events: outbox.NewWriter(ids, "merchant"), box: box}
}

// 主体类型与计费方式均为系统边界枚举。
func validEntityType(v string) bool { return v == "individual" || v == "enterprise" }
func validChargeBy(v string) bool   { return v == "quantity" || v == "weight" }

func validateInput(in *merchant.ApplicationInput) error {
	if in.GetApplicantStaffId() <= 0 {
		return errs.InvalidField("applicant_staff_id", "申请人不能为空")
	}
	if !validEntityType(in.GetEntityType()) {
		return errs.InvalidField("entity_type", "主体类型不合法")
	}
	if in.GetEntityName() == "" || in.GetCreditCode() == "" || in.GetLegalPerson() == "" || in.GetContact() == "" {
		return errs.Invalid("申请资料不完整")
	}
	return nil
}

// applicationExtras 序列化申请的经营类目与执照图片（JSON 列）。
func applicationExtras(in *merchant.ApplicationInput) (categories, images []byte, err error) {
	if categories, err = json.Marshal(in.GetCategoryIds()); err != nil {
		return nil, nil, fmt.Errorf("merchant: 序列化申请类目: %w", err)
	}
	if images, err = json.Marshal(in.GetLicenseImages()); err != nil {
		return nil, nil, fmt.Errorf("merchant: 序列化执照图片: %w", err)
	}
	return categories, images, nil
}

// CreateApplication 创建草稿；同一申请人只能有一份申请，被驳回后在原申请上修改再提交。
func (s *Service) CreateApplication(ctx context.Context, req *merchant.ApplicationInput) (*merchant.Application, error) {
	if err := validateInput(req); err != nil {
		return nil, err
	}
	var existing string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM merchant_application WHERE applicant_staff_id=? ORDER BY id DESC LIMIT 1`,
		req.GetApplicantStaffId()).Scan(&existing)
	if err == nil {
		return nil, errs.Conflict(existing)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("merchant: 查询已有申请: %w", err)
	}
	categories, images, err := applicationExtras(req)
	if err != nil {
		return nil, err
	}
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO merchant_application
(id, applicant_staff_id, entity_type, entity_name, credit_code, legal_person, contact, contact_phone, shop_name,
 apply_category_ids, license_images, status, version, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'draft', 0, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
		id, req.GetApplicantStaffId(), req.GetEntityType(), req.GetEntityName(), req.GetCreditCode(), req.GetLegalPerson(), req.GetContact(),
		req.GetContactPhone(), req.GetShopName(), categories, images)
	if err != nil {
		if store.IsDuplicate(err) {
			return nil, errs.Business("CREDIT_CODE_ACTIVE", "该统一社会信用代码已有有效申请")
		}
		return nil, fmt.Errorf("merchant: 创建入驻申请: %w", err)
	}
	return s.loadApplication(ctx, id)
}

func (s *Service) SaveApplication(ctx context.Context, req *merchant.SaveApplicationReq) (*merchant.Application, error) {
	if req.GetId() <= 0 {
		return nil, errs.InvalidField("id", "申请不能为空")
	}
	in := req.GetInput()
	if err := validateInput(in); err != nil {
		return nil, err
	}
	// 按申请人做归属校验：他人的申请与不存在不区分。
	var status string
	var version int32
	err := s.db.QueryRowContext(ctx, `SELECT status, version FROM merchant_application WHERE id=? AND applicant_staff_id=?`,
		req.GetId(), in.GetApplicantStaffId()).Scan(&status, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询申请: %w", err)
	}
	if status != "draft" && status != "rejected" {
		return nil, errs.Conflict(status)
	}
	if version != req.GetVersion() {
		return nil, errs.VersionMismatch.With("current_version", version)
	}
	categories, images, err := applicationExtras(in)
	if err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE merchant_application
SET entity_type=?, entity_name=?, credit_code=?, legal_person=?, contact=?, contact_phone=?, shop_name=?,
 apply_category_ids=?, license_images=?, status='draft', submitted_at=NULL, version=version+1, updated_at=UTC_TIMESTAMP(3)
WHERE id=? AND applicant_staff_id=? AND version=? AND status IN ('draft','rejected')`, in.GetEntityType(), in.GetEntityName(), in.GetCreditCode(), in.GetLegalPerson(), in.GetContact(),
		in.GetContactPhone(), in.GetShopName(), categories, images, req.GetId(), in.GetApplicantStaffId(), req.GetVersion())
	n, err := store.Affected(res, err)
	if err != nil {
		if store.IsDuplicate(err) {
			return nil, errs.Business("CREDIT_CODE_ACTIVE", "该统一社会信用代码已有有效申请")
		}
		return nil, fmt.Errorf("merchant: 保存申请: %w", err)
	}
	if n == 0 {
		return nil, errs.VersionMismatch
	}
	return s.loadApplication(ctx, req.GetId())
}

// SubmitApplication 提交审核：资料齐全才能提交；生成列唯一索引保证同一信用代码只有一个有效申请。
func (s *Service) SubmitApplication(ctx context.Context, req *merchant.SubmitApplicationReq) (*merchant.Application, error) {
	app, err := s.loadApplication(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if app.GetInput().GetApplicantStaffId() != req.GetApplicantStaffId() {
		return nil, errs.NotFound
	}
	if app.GetVersion() != req.GetVersion() {
		return nil, errs.VersionMismatch.With("current_version", app.GetVersion())
	}
	if app.GetStatus() != "draft" && app.GetStatus() != "rejected" {
		return nil, errs.Conflict(app.GetStatus())
	}
	missing := map[string]string{}
	if app.GetInput().GetShopName() == "" {
		missing["shop_name"] = "请填写店铺名称"
	}
	if len(app.GetInput().GetCategoryIds()) == 0 {
		missing["categories"] = "至少选择一个经营类目"
	}
	licenses := app.GetInput().GetLicenseImages()
	if len(licenses) == 0 || len(licenses) > 9 {
		missing["license_images"] = "请上传 1 至 9 张营业执照"
	}
	if len(missing) > 0 {
		return nil, errs.Invalid("入驻资料不完整").With("fields", missing)
	}
	if err := checkApplicationLicenses(ctx, s.db, req.GetApplicantStaffId(), licenses); err != nil {
		return nil, err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE merchant_application
SET status='pending_review', reject_reason='', submitted_at=UTC_TIMESTAMP(3), version=version+1, updated_at=UTC_TIMESTAMP(3)
WHERE id=? AND version=?`, req.GetId(), app.GetVersion())
	if err != nil {
		if store.IsDuplicate(err) {
			return nil, errs.Business("CREDIT_CODE_ACTIVE", "该统一社会信用代码已有有效申请")
		}
		return nil, fmt.Errorf("merchant: 提交申请: %w", err)
	}
	n, err := store.Affected(res, nil)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, errs.VersionMismatch
	}
	return s.loadApplication(ctx, req.GetId())
}

// DecideApplication 运营审核决定：锁定申请行，状态为 pending_review 且 version 一致才处理，并发审核只有一个成功。
// 驳回保存原因；通过时在同一事务内建店（店名取申请的 shop_name，字标取店名首字）、申请人成为店主、落经营类目与佣金方案、
// 建默认运费模板并写 merchant.approved。店名已被占用时整体回滚，申请保持 pending_review，返回 SHOP_NAME_EXISTS。
func (s *Service) DecideApplication(ctx context.Context, req *merchant.DecideApplicationReq) (*merchant.Application, error) {
	if req.GetApplicationId() <= 0 {
		return nil, errs.InvalidField("application_id", "申请不能为空")
	}
	ids := []int64{}
	var categories []byte
	if req.GetApprove() {
		seen := map[int64]bool{}
		for _, id := range req.GetCategoryIds() {
			if id <= 0 {
				return nil, errs.InvalidField("category_ids", "类目不合法")
			}
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		var err error
		categories, err = json.Marshal(ids)
		if err != nil {
			return nil, fmt.Errorf("merchant: 序列化经营类目: %w", err)
		}
	} else if req.GetRejectReason() == "" {
		return nil, errs.InvalidField("reject_reason", "驳回原因不能为空")
	}
	status := "rejected"
	if req.GetApprove() {
		status = "approved"
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var current, shopName string
		var version int32
		var applicantStaffID int64
		var submitted sql.NullTime
		var images []byte
		err := tx.QueryRowContext(ctx, `SELECT status, version, applicant_staff_id, shop_name, submitted_at, license_images
FROM merchant_application WHERE id=? FOR UPDATE`, req.GetApplicationId()).
			Scan(&current, &version, &applicantStaffID, &shopName, &submitted, &images)
		if errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		}
		if err != nil {
			return err
		}
		if current != "pending_review" {
			return errs.Conflict(current)
		}
		if version != req.GetVersion() {
			return errs.VersionMismatch.With("current_version", version)
		}
		if req.GetApprove() {
			var keys []string
			if !submitted.Valid || len(images) == 0 {
				return licenseResubmitRequired
			}
			if err := json.Unmarshal(images, &keys); err != nil {
				return licenseResubmitRequired
			}
			if err := checkApplicationLicenses(ctx, tx, applicantStaffID, keys); err != nil {
				return err
			}
		}
		if req.GetApprove() && shopName == "" {
			// 迁移 0003 之前提交的申请没有店铺名称。
			return errs.Business("SHOP_NAME_REQUIRED", "申请缺少店铺名称，请驳回让商家补充")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE merchant_application
SET status=?, reject_reason=?, commission_plan_id=?, category_ids=?, version=version+1, updated_at=UTC_TIMESTAMP(3)
WHERE id=?`,
			status, req.GetRejectReason(), req.GetCommissionPlanId(), categories, req.GetApplicationId()); err != nil {
			return err
		}
		if !req.GetApprove() {
			return nil
		}
		shopID, err := s.ids.Next()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO shop
(id, application_id, name, wordmark, status, commission_plan_id, created_at, updated_at)
VALUES (?, ?, ?, ?, 'active', ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
			shopID, req.GetApplicationId(), shopName, string([]rune(shopName)[:1]), req.GetCommissionPlanId()); err != nil {
			var me *mysql.MySQLError
			if errors.As(err, &me) && me.Number == 1062 && strings.Contains(me.Message, "uk_name") {
				return errs.Business("SHOP_NAME_EXISTS", "店铺名已被占用，请驳回让商家修改店铺名称")
			}
			return err
		}
		// 申请人即店主；店主只在这里产生。
		if _, err := tx.ExecContext(ctx, `INSERT INTO shop_staff (shop_id, account_id, role, created_at)
VALUES (?, ?, 'owner', UTC_TIMESTAMP(3))`, shopID, applicantStaffID); err != nil {
			return err
		}
		for _, categoryID := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO shop_category (shop_id, category_id) VALUES (?, ?)`, shopID, categoryID); err != nil {
				return err
			}
		}
		// 默认运费模板：按件计费、首件续件均免运费，无门槛、不排除地区，由商家再调整。
		templateID, err := s.ids.Next()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO shipping_template
(id, shop_id, name, charge_by, rules, free_threshold_cents, excluded_regions, created_at, updated_at)
VALUES (?, ?, '默认运费模板', 'quantity', ?, 0, '[]', UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`, templateID, shopID, defaultShippingRules); err != nil {
			return err
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{Topic: "vc_merchant", Tag: "approved", Type: "merchant.approved", ShardingKey: fmt.Sprint(shopID),
			Data: map[string]any{"shop_id": fmt.Sprint(shopID), "application_id": fmt.Sprint(req.GetApplicationId()), "state_version": 1,
				"owner_id": fmt.Sprint(applicantStaffID), "shop_name": shopName, "wordmark": string([]rune(shopName)[:1])}})
		return err
	})
	if err != nil {
		if _, ok := errs.As(err); ok {
			return nil, err
		}
		return nil, fmt.Errorf("merchant: 审核决定: %w", err)
	}
	return s.loadApplication(ctx, req.GetApplicationId())
}

// CheckLegacyData 检查旧版本留下的“已通过但未建店”的申请（旧版审核通过与建店分两次调用，中间失败会停在 approved、shop_id=0）。
// 这些申请占着信用代码却没有店铺，新版本不再提供单独建店的接口，存在时拒绝启动：
// 先把它们改回 pending_review，再由运营重新审核（通过时同事务建店）。
func (s *Service) CheckLegacyData(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT a.id FROM merchant_application a LEFT JOIN shop s ON s.application_id=a.id
WHERE a.status='approved' AND s.id IS NULL ORDER BY a.id`)
	if err != nil {
		return fmt.Errorf("merchant: 检查已通过未建店的申请: %w", err)
	}
	defer rows.Close()
	var legacy []string
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return err
		}
		legacy = append(legacy, strconv.FormatInt(id, 10))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(legacy) > 0 {
		return fmt.Errorf("merchant: %d 份申请已通过但未建店（如 %s），需先改回 pending_review 并重新审核后再启动",
			len(legacy), strings.Join(legacy[:min(len(legacy), 5)], ", "))
	}
	return nil
}

// loadApplication 读取申请及关联店铺 id（0 表示尚未建店）。
func (s *Service) loadApplication(ctx context.Context, id int64) (*merchant.Application, error) {
	a := merchant.Application{Input: &merchant.ApplicationInput{}}
	var shopID sql.NullInt64
	var contactPhone, shopName, reason string
	var categories, images []byte
	var submitted sql.NullTime
	err := s.db.QueryRowContext(ctx, `SELECT a.id, a.applicant_staff_id, a.entity_type, a.entity_name, a.credit_code,
a.legal_person, a.contact, a.contact_phone, a.shop_name, a.apply_category_ids, a.license_images, a.submitted_at,
a.status, a.reject_reason, a.version, (SELECT id FROM shop WHERE application_id=a.id)
FROM merchant_application a WHERE a.id=?`, id).
		Scan(&a.Id, &a.Input.ApplicantStaffId, &a.Input.EntityType, &a.Input.EntityName, &a.Input.CreditCode,
			&a.Input.LegalPerson, &a.Input.Contact, &contactPhone, &shopName, &categories, &images, &submitted,
			&a.Status, &reason, &a.Version, &shopID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询申请: %w", err)
	}
	a.ShopId = shopID.Int64
	a.Input.ContactPhone, a.Input.ShopName = &contactPhone, &shopName
	if reason != "" {
		a.RejectReason = &reason
	}
	// 迁移 0003 之前的申请这两列为 NULL。
	if len(categories) > 0 {
		if err := json.Unmarshal(categories, &a.Input.CategoryIds); err != nil {
			return nil, fmt.Errorf("merchant: 解析申请类目: %w", err)
		}
	}
	if len(images) > 0 {
		if err := json.Unmarshal(images, &a.Input.LicenseImages); err != nil {
			return nil, fmt.Errorf("merchant: 解析执照图片: %w", err)
		}
	}
	if submitted.Valid {
		ms := submitted.Time.UnixMilli()
		a.SubmittedAtMs = &ms
	}
	return &a, nil
}

func (s *Service) GetById(ctx context.Context, req *merchant.ByIdReq) (*merchant.Application, error) {
	return s.loadApplication(ctx, req.GetId())
}

func (s *Service) GetCurrentApplication(ctx context.Context, req *merchant.ByStaffReq) (*merchant.Application, error) {
	if req.GetApplicantStaffId() <= 0 {
		return nil, errs.InvalidField("applicant_staff_id", "申请人不能为空")
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM merchant_application WHERE applicant_staff_id=? ORDER BY id DESC LIMIT 1`,
		req.GetApplicantStaffId()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询当前申请: %w", err)
	}
	return s.loadApplication(ctx, id)
}

// loadShop 读取店铺；q 可以是 *sql.DB 或 *sql.Tx。
func loadShop(ctx context.Context, q store.Querier, id int64) (*merchant.Shop, error) {
	var sh merchant.Shop
	var logo sql.NullString
	err := q.QueryRowContext(ctx, `SELECT id, application_id, name, logo_key, status, commission_plan_id, rating
FROM shop WHERE id=?`, id).
		Scan(&sh.Id, &sh.ApplicationId, &sh.Name, &logo, &sh.Status, &sh.CommissionPlanId, &sh.Rating)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询店铺: %w", err)
	}
	if logo.Valid {
		sh.LogoKey = &logo.String
	}
	return &sh, nil
}

func (s *Service) GetShop(ctx context.Context, req *merchant.ByIdReq) (*merchant.Shop, error) {
	return loadShop(ctx, s.db, req.GetId())
}

func (s *Service) SetShopStatus(ctx context.Context, req *merchant.SetShopStatusReq) (*merchant.Empty, error) {
	if req.GetStatus() != "active" && req.GetStatus() != "frozen" {
		return nil, errs.InvalidField("status", "店铺状态不合法")
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var from, name, wordmark string
		var stateVersion, ownerID int64
		if err := tx.QueryRowContext(ctx, `SELECT status, name, wordmark, state_version,
		(SELECT staff.account_id FROM shop_staff staff WHERE staff.shop_id=shop.id AND staff.role='owner')
		FROM shop WHERE id=? FOR UPDATE`, req.GetId()).Scan(&from, &name, &wordmark, &stateVersion, &ownerID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			return err
		}
		if from == req.GetStatus() {
			return nil
		}
		if from != "active" && from != "frozen" {
			return errs.Conflict(from)
		}
		res, err := tx.ExecContext(ctx, `UPDATE shop SET status=?, state_version=state_version+1, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, req.GetStatus(), req.GetId())
		n, err := store.Affected(res, err)
		if err != nil {
			return err
		}
		if n == 0 {
			return errs.NotFound
		}
		tag := "frozen"
		if req.GetStatus() == "active" {
			tag = "unfrozen"
		}
		_, err = s.events.Add(ctx, tx, outbox.Event{Topic: "vc_merchant", Tag: tag, Type: "merchant." + tag,
			ShardingKey: strconv.FormatInt(req.GetId(), 10),
			Data: map[string]any{"shop_id": strconv.FormatInt(req.GetId(), 10), "state_version": stateVersion + 1,
				"owner_id": strconv.FormatInt(ownerID, 10), "shop_name": name, "wordmark": wordmark}})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("merchant: 切换店铺状态: %w", err)
	}
	return &merchant.Empty{}, nil
}

func (s *Service) ListShops(ctx context.Context, req *merchant.ListShopsReq) (*merchant.ListShopsResp, error) {
	if req.GetAccountId() <= 0 {
		return nil, errs.InvalidField("account_id", "账号不能为空")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT s.id, s.application_id, s.name, s.logo_key, s.status, s.commission_plan_id, s.rating
FROM shop s JOIN shop_staff st ON st.shop_id=s.id WHERE st.account_id=? ORDER BY s.id`, req.GetAccountId())
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询关联店铺: %w", err)
	}
	defer rows.Close()
	var items []*merchant.Shop
	for rows.Next() {
		var sh merchant.Shop
		var logo sql.NullString
		if err := rows.Scan(&sh.Id, &sh.ApplicationId, &sh.Name, &logo, &sh.Status, &sh.CommissionPlanId, &sh.Rating); err != nil {
			return nil, err
		}
		if logo.Valid {
			sh.LogoKey = &logo.String
		}
		items = append(items, &sh)
	}
	return &merchant.ListShopsResp{Items: items}, rows.Err()
}

// AddShopStaff 把已有账号关联到店铺；店主只在审核通过建店时产生，这里只能选运营、客服或财务。
func (s *Service) AddShopStaff(ctx context.Context, req *merchant.AddShopStaffReq) (*merchant.Empty, error) {
	if req.GetShopId() <= 0 || req.GetAccountId() <= 0 || !invitableRole(req.GetRole()) {
		return nil, errs.Invalid("店铺、账号或角色不合法（店主只在建店时产生）")
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO shop_staff (shop_id, account_id, role, created_at)
VALUES (?, ?, ?, UTC_TIMESTAMP(3))`, req.GetShopId(), req.GetAccountId(), req.GetRole())
	if err != nil {
		if store.IsDuplicate(err) {
			return nil, errs.Business("STAFF_ALREADY_LINKED", "该账号已关联此店铺")
		}
		return nil, fmt.Errorf("merchant: 关联店铺员工: %w", err)
	}
	return &merchant.Empty{}, nil
}

// SetShopCategories 同事务整批替换经营类目。
func (s *Service) SetShopCategories(ctx context.Context, req *merchant.SetShopCategoriesReq) (*merchant.Empty, error) {
	if req.GetShopId() <= 0 {
		return nil, errs.InvalidField("shop_id", "店铺不能为空")
	}
	// 入参去重，避免重复 id 触发主键冲突。
	ids := make([]int64, 0, len(req.GetCategoryIds()))
	seen := make(map[int64]bool, len(req.GetCategoryIds()))
	for _, categoryID := range req.GetCategoryIds() {
		if categoryID <= 0 {
			return nil, errs.InvalidField("category_ids", "类目不合法")
		}
		if !seen[categoryID] {
			seen[categoryID] = true
			ids = append(ids, categoryID)
		}
	}
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// 锁店铺行串行化同一店铺的并发替换，避免交错写入退化为并集。
		var exists int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM shop WHERE id=? FOR UPDATE`, req.GetShopId()).Scan(&exists); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return errs.NotFound
			}
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM shop_category WHERE shop_id=?`, req.GetShopId()); err != nil {
			return err
		}
		for _, categoryID := range ids {
			if _, err := tx.ExecContext(ctx, `INSERT INTO shop_category (shop_id, category_id) VALUES (?, ?)`, req.GetShopId(), categoryID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("merchant: 设置经营类目: %w", err)
	}
	return &merchant.Empty{}, nil
}

// ListShopCategories 返回店铺的类目 id，供配置回显。
func (s *Service) ListShopCategories(ctx context.Context, req *merchant.ByIdReq) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT category_id FROM shop_category WHERE shop_id=? ORDER BY category_id`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询经营类目: %w", err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func validJSON(v string) bool { return v != "" && json.Valid([]byte(v)) }

func validateShipping(in *merchant.ShippingTemplateInput) error {
	if in.GetShopId() <= 0 || !validChargeBy(in.GetChargeBy()) {
		return errs.Invalid("店铺或计费方式不合法")
	}
	if !validJSON(in.GetRules()) || !validJSON(in.GetExcludedRegions()) || in.GetFreeThresholdCents() < 0 {
		return errs.Invalid("运费规则不合法")
	}
	return nil
}

// defaultShippingRules 是首续规则的 JSON 结构：首件/首重单位与费用、续件/续重单位与费用（分）。
const defaultShippingRules = `{"first_unit":1,"first_cents":0,"extra_unit":1,"extra_cents":0}`

// SaveShippingTemplate id 为 0 时新建，否则整行更新；更新按 shop_id 做归属校验。
func (s *Service) SaveShippingTemplate(ctx context.Context, req *merchant.SaveShippingTemplateReq) (*merchant.ShippingTemplate, error) {
	in := req.GetInput()
	if err := validateShipping(in); err != nil {
		return nil, err
	}
	id := req.GetId()
	if id == 0 {
		var err error
		id, err = s.ids.Next()
		if err != nil {
			return nil, err
		}
		_, err = s.db.ExecContext(ctx, `INSERT INTO shipping_template
(id, shop_id, name, charge_by, rules, free_threshold_cents, excluded_regions, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, UTC_TIMESTAMP(3), UTC_TIMESTAMP(3))`,
			id, in.GetShopId(), in.GetName(), in.GetChargeBy(), in.GetRules(), in.GetFreeThresholdCents(), in.GetExcludedRegions())
		if err != nil {
			return nil, fmt.Errorf("merchant: 创建运费模板: %w", err)
		}
	} else {
		var chargeBy string
		err := s.db.QueryRowContext(ctx, `SELECT charge_by FROM shipping_template WHERE id=? AND shop_id=?`, id, in.GetShopId()).Scan(&chargeBy)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, errs.NotFound
		}
		if err != nil {
			return nil, err
		}
		if chargeBy != in.GetChargeBy() {
			return nil, errs.InvalidField("charge_by", "计费方式创建后固定，请新建模板并修改商品引用")
		}
		res, err := s.db.ExecContext(ctx, `UPDATE shipping_template SET name=?, rules=?, free_threshold_cents=?, excluded_regions=?, updated_at=UTC_TIMESTAMP(3)
WHERE id=? AND shop_id=?`,
			in.GetName(), in.GetRules(), in.GetFreeThresholdCents(), in.GetExcludedRegions(), id, in.GetShopId())
		n, err := store.Affected(res, err)
		if err != nil {
			return nil, fmt.Errorf("merchant: 更新运费模板: %w", err)
		}
		if n == 0 {
			return nil, errs.NotFound
		}
	}
	return &merchant.ShippingTemplate{Id: id, Input: in}, nil
}

func (s *Service) GetShippingTemplate(ctx context.Context, req *merchant.ByIdReq) (*merchant.ShippingTemplate, error) {
	t := merchant.ShippingTemplate{Input: &merchant.ShippingTemplateInput{}}
	var name string
	err := s.db.QueryRowContext(ctx, `SELECT id, shop_id, name, charge_by, rules, free_threshold_cents, excluded_regions
FROM shipping_template WHERE id=?`, req.GetId()).
		Scan(&t.Id, &t.Input.ShopId, &name, &t.Input.ChargeBy, &t.Input.Rules, &t.Input.FreeThresholdCents, &t.Input.ExcludedRegions)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("merchant: 查询运费模板: %w", err)
	}
	t.Input.Name = &name
	return &t, nil
}
