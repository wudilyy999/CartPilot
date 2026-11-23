// Package service 实现 marketing 服务的优惠券子域（docs/platform/04 §4、08 §2.1、09 §5）：
// 模板、领券、锁/核销/解锁，全部以数据库事务为真相并保证幂等。
package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/google/uuid"
)

const lockWindow = 35 * time.Minute

type Service struct {
	db              *sql.DB
	ids             *idgen.Generator
	log             *slog.Logger
	flashJobAfterID int64 // 仅供串行执行的秒杀定时任务使用
	Flash           *Flash
	Orders          OrderStateReader
	GetSkus         func(context.Context, *product.GetSkusReq) (*product.SkuSnapshots, error)
	ReadTrade       func(context.Context, *order.GetTradeReq) (*order.TradeView, error)
	GetProduct      func(context.Context, *product.GetReq) (*product.ProductDetail, error)
}

func New(db *sql.DB, ids *idgen.Generator, log *slog.Logger) *Service {
	return &Service{db: db, ids: ids, log: log}
}

func (s *Service) CreateTemplate(ctx context.Context, req *marketing.TemplateInput) (int64, error) {
	if len(req.GetProductIds()) > 0 {
		return 0, errs.InvalidField("product_ids", "指定商品券须通过店铺券创建接口")
	}
	if req.GetIssuer() != "platform" && req.GetIssuer() != "shop" {
		return 0, errs.InvalidField("issuer", "发行方不合法")
	}
	if req.GetType() != "full_reduction" && req.GetType() != "discount" {
		return 0, errs.InvalidField("type", "券类型不合法")
	}
	if req.GetTotal() <= 0 || req.GetPerUserLimit() <= 0 || req.GetValidFromMs() >= req.GetValidToMs() {
		return 0, errs.Invalid("券参数不合法")
	}
	if utf8.RuneCountInString(req.GetCampaignTitle()) > 80 || len(req.GetOperationId()) > 36 {
		return 0, errs.Invalid("活动名或请求号超长")
	}
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO coupon_template
(id, issuer, shop_id, type, threshold_cents, value, max_discount_cents, total, per_user_limit, valid_from, valid_to, status, created_at, updated_at, campaign_title, operation_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'draft', ?, ?, ?, ?)`,
		id, req.GetIssuer(), req.GetShopId(), req.GetType(), req.GetThresholdCents(), req.GetValue(),
		req.GetMaxDiscountCents(), req.GetTotal(), req.GetPerUserLimit(),
		time.UnixMilli(req.GetValidFromMs()).UTC(), time.UnixMilli(req.GetValidToMs()).UTC(), now, now, req.CampaignTitle, req.OperationId)
	if err != nil {
		return 0, fmt.Errorf("marketing: 创建券模板: %w", err)
	}
	return id, nil
}

// templateColumns 与 scanTemplate 配套：查询券模板的列（表别名 t）。
const templateColumns = `t.id, t.issuer, t.shop_id, t.type, t.threshold_cents, t.value, t.max_discount_cents, t.total, t.per_user_limit, t.valid_from, t.valid_to, t.status, t.claimed, t.campaign_title, t.operation_id, t.scope`

func scanTemplate(row interface{ Scan(...any) error }, extra ...any) (*marketing.Template, error) {
	v := &marketing.Template{Input: &marketing.TemplateInput{}}
	t := v.Input
	var from, to time.Time
	var scope []byte
	if err := row.Scan(append([]any{&v.Id, &t.Issuer, &t.ShopId, &t.Type, &t.ThresholdCents, &t.Value, &t.MaxDiscountCents, &t.Total, &t.PerUserLimit, &from, &to, &v.Status, &v.Claimed, &t.CampaignTitle, &t.OperationId, &scope}, extra...)...); err != nil {
		return nil, err
	}
	if len(scope) > 0 {
		if err := json.Unmarshal(scope, &t.ProductIds); err != nil {
			return nil, err
		}
	}
	t.ValidFromMs, t.ValidToMs = from.UnixMilli(), to.UnixMilli()
	v.Title = heldCoupon{kind: t.Type, threshold: t.ThresholdCents, value: t.Value}.title()
	return v, nil
}

func (s *Service) GetTemplate(ctx context.Context, req *marketing.ByIdReq) (*marketing.Template, error) {
	v, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.id=?`, req.GetId()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, fmt.Errorf("marketing: 查询券模板: %w", err)
	}
	return v, nil
}

func validateOperationID(value string) error {
	id, err := uuid.Parse(value)
	if err != nil || id.String() != value || id.Version() != 4 || id.Variant() != uuid.RFC4122 {
		return errs.InvalidField("operation_id", "需要原审计请求号（UUIDv4）")
	}
	return nil
}

func (s *Service) GetPlatformTemplateByOperation(ctx context.Context, req *marketing.ByOperationIdReq) (*marketing.Template, error) {
	if err := validateOperationID(req.OperationId); err != nil {
		return nil, err
	}
	v, err := scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.operation_id=? AND t.issuer='platform' AND t.shop_id=0`, req.OperationId))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	return v, err
}

func (s *Service) ListPlatformTemplates(ctx context.Context, req *marketing.AdminPage) (*marketing.PlatformTemplates, error) {
	if req.GetOffset() < 0 || req.GetLimit() < 1 || req.GetLimit() > 100 {
		return nil, errs.Invalid("分页参数不合法")
	}
	result := &marketing.PlatformTemplates{Items: []*marketing.Template{}}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM coupon_template WHERE issuer='platform' AND shop_id=0`).Scan(&result.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.issuer='platform' AND t.shop_id=0 ORDER BY t.id DESC LIMIT ? OFFSET ?`,
		req.GetLimit(), req.GetOffset())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		result.Items = append(result.Items, v)
	}
	return result, rows.Err()
}

func (s *Service) ActivateTemplate(ctx context.Context, req *marketing.ByIdReq) (*marketing.Empty, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE coupon_template SET status='active', updated_at=UTC_TIMESTAMP(3) WHERE id=? AND status='draft'`, req.GetId())
	if err != nil {
		return nil, fmt.Errorf("marketing: 激活券模板: %w", err)
	}
	n, err := store.Affected(res, nil)
	if err != nil {
		return nil, err
	}
	if n != 1 {
		t, e := s.GetTemplate(ctx, req)
		if e != nil {
			return nil, e
		}
		return nil, errs.Conflict(t.GetStatus())
	}
	return &marketing.Empty{}, nil
}

// ListAvailable 可领券（B-MKT-01/03）：进行中且在有效期内的模板，附当前用户已领张数，按 id 翻页。
func (s *Service) ListAvailable(ctx context.Context, req *marketing.ListAvailableReq) (*marketing.ListAvailableResp, error) {
	if req.GetLimit() <= 0 || req.GetLimit() > 50 || req.GetOffset() < 0 {
		return nil, errs.Invalid("分页参数不合法")
	}
	// 候选模板逐个分支走 (status, issuer, shop_id) 索引；“平台券或本店券”拆成 UNION ALL，避免 OR 退化为全表扫描。
	live := ` FROM coupon_template WHERE status='active' AND valid_from <= UTC_TIMESTAMP(3) AND valid_to > UTC_TIMESTAMP(3)`
	candidates := `SELECT id` + live
	args := []any{req.GetUserId()}
	switch {
	case req.IsSetShopId() && req.GetShopOnly():
		candidates += ` AND issuer='shop' AND shop_id=?`
		args = append(args, req.GetShopId())
	case req.IsSetShopId():
		candidates = `SELECT id` + live + ` AND issuer='platform' UNION ALL SELECT id` + live + ` AND issuer='shop' AND shop_id=?`
		args = append(args, req.GetShopId())
	}
	query := `SELECT ` + templateColumns + `, (SELECT COUNT(*) FROM user_coupon c WHERE c.template_id=t.id AND c.user_id=?)
FROM (` + candidates + `) ids JOIN coupon_template t ON t.id=ids.id`
	if req.IsSetSpuId() {
		if !req.IsSetShopId() || req.GetSpuId() <= 0 {
			return nil, errs.InvalidField("spu_id", "商品或店铺不合法")
		}
		query += ` WHERE (t.scope IS NULL OR JSON_TYPE(t.scope)='NULL' OR JSON_LENGTH(t.scope)=0 OR JSON_CONTAINS(t.scope, JSON_ARRAY(?)))`
		args = append(args, req.GetSpuId())
	}
	query += ` ORDER BY t.id LIMIT ? OFFSET ?`
	args = append(args, req.GetLimit()+1, req.GetOffset())
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("marketing: 查询可领券: %w", err)
	}
	defer rows.Close()
	resp := &marketing.ListAvailableResp{Items: []*marketing.AvailableTemplate{}}
	for rows.Next() {
		item := &marketing.AvailableTemplate{}
		if item.Template, err = scanTemplate(rows, &item.Mine); err != nil {
			return nil, err
		}
		resp.Items = append(resp.Items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(resp.Items) > int(req.GetLimit()) {
		resp.Items, resp.HasMore = resp.Items[:req.GetLimit()], true
	}
	return resp, nil
}

// Claim 领券：模板行锁串行化库存与限领；带幂等键时重试返回同一张券。
func (s *Service) Claim(ctx context.Context, req *marketing.ClaimReq) (*marketing.ClaimResp, error) {
	if key := req.GetIdempotencyKey(); key != "" {
		var existing int64
		err := s.db.QueryRowContext(ctx, `SELECT id FROM user_coupon WHERE user_id=? AND template_id=? AND idempotency_key=?`,
			req.GetUserId(), req.GetTemplateId(), key).Scan(&existing)
		if err == nil {
			return s.claimed(ctx, req, existing)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("marketing: 查询幂等领券: %w", err)
		}
	}
	var userCouponID int64
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var perUser int32
		var total, claimed int64
		var status string
		var validFrom, validTo time.Time
		if err := tx.QueryRowContext(ctx, `SELECT per_user_limit, valid_from, valid_to, total, claimed, status FROM coupon_template WHERE id=? FOR UPDATE`, req.GetTemplateId()).
			Scan(&perUser, &validFrom, &validTo, &total, &claimed, &status); errors.Is(err, sql.ErrNoRows) {
			return errs.Business("COUPON_NOT_FOUND", "券不可领")
		} else if err != nil {
			return err
		}
		if key := req.GetIdempotencyKey(); key != "" {
			err := tx.QueryRowContext(ctx, `SELECT id FROM user_coupon WHERE user_id=? AND template_id=? AND idempotency_key=?`,
				req.GetUserId(), req.GetTemplateId(), key).Scan(&userCouponID)
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		now := time.Now().UTC()
		if err := claimAvailability(status, validFrom, validTo, now, total, claimed); err != nil {
			return err
		}
		var mine int32
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_coupon WHERE template_id=? AND user_id=?`, req.GetTemplateId(), req.GetUserId()).Scan(&mine); err != nil {
			return err
		}
		if mine >= perUser {
			return errs.Business("COUPON_LIMIT_REACHED", "已达限领")
		}
		id, err := s.issueCoupon(ctx, tx, req.GetUserId(), req.GetTemplateId(), mine, req.GetIdempotencyKey(), validTo, now)
		if err != nil {
			if store.IsDuplicate(err) {
				// 并发同幂等键：查回先发的那张。
				return tx.QueryRowContext(ctx, `SELECT id FROM user_coupon WHERE user_id=? AND template_id=? AND idempotency_key=?`,
					req.GetUserId(), req.GetTemplateId(), req.GetIdempotencyKey()).Scan(&userCouponID)
			}
			return err
		}
		userCouponID = id
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.claimed(ctx, req, userCouponID)
}

// claimAvailability 普通领券与助手领券共用发放状态、时间、余量规则。
func claimAvailability(status string, validFrom, validTo, now time.Time, total, claimed int64) error {
	switch {
	case status != "active":
		return errs.Business("COUPON_NOT_FOUND", "券不可领")
	case now.Before(validFrom):
		return errs.Business("COUPON_NOT_STARTED", "券未开始")
	case !now.Before(validTo):
		return errs.Business("COUPON_ENDED", "券已结束")
	case claimed >= total:
		return errs.Business("COUPON_EXHAUSTED", "券已领完")
	}
	return nil
}

// issueCoupon 调用方持有模板行锁且已经核对余量与限领，发券与更新计数同事务。
func (s *Service) issueCoupon(ctx context.Context, tx *sql.Tx, userID, templateID int64, mine int32, key string, validTo, now time.Time) (int64, error) {
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_coupon (id, template_id, user_id, claim_seq, status, idempotency_key, expires_at, created_at, updated_at)
VALUES (?, ?, ?, ?, 'unused', ?, ?, ?, ?)`, id, templateID, userID, mine+1, key, validTo, now, now); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE coupon_template SET claimed=claimed+1, updated_at=? WHERE id=?`, now, templateID); err != nil {
		return 0, err
	}
	return id, nil
}

// claimed 组装领券结果：这张券、所属模板与该用户在模板下的张数。
func (s *Service) claimed(ctx context.Context, req *marketing.ClaimReq, id int64) (*marketing.ClaimResp, error) {
	resp := &marketing.ClaimResp{UserCouponId: id, Coupon: &marketing.MyCoupon{Coupon: &marketing.UserCoupon{Id: id}}}
	var exp time.Time
	var err error
	resp.Coupon.Template, err = scanTemplate(s.db.QueryRowContext(ctx, `SELECT `+templateColumns+`, c.template_id, c.status, c.expires_at, `+mineCount+`
FROM user_coupon c JOIN coupon_template t ON t.id=c.template_id WHERE c.id=? AND c.user_id=?`, id, req.GetUserId()),
		&resp.Coupon.Coupon.TemplateId, &resp.Coupon.Coupon.Status, &exp, &resp.Coupon.Mine)
	if err != nil {
		return nil, fmt.Errorf("marketing: 查询已领券: %w", err)
	}
	resp.Coupon.Coupon.ExpiresAtMs = exp.UnixMilli()
	return resp, nil
}

// mineCount 是券 c 的主人在同一模板下的已领张数（子查询）。
const mineCount = `(SELECT COUNT(*) FROM user_coupon m WHERE m.template_id=c.template_id AND m.user_id=c.user_id)`

// mineGroups 是我的券三组的筛选条件（表别名 c）：过期未用的券库里仍为 unused，按 expires_at 归入已过期；
// 锁定券已用于待付款订单，关单后会回到未使用，所以算在未使用组。
var mineGroups = map[string]string{
	"unused":  `c.status IN ('unused','locked') AND (c.status='locked' OR c.expires_at > UTC_TIMESTAMP(3))`,
	"used":    `c.status='used'`,
	"expired": `(c.status='expired' OR (c.status='unused' AND c.expires_at <= UTC_TIMESTAMP(3)))`,
}

// ListMine 我的券（B-MKT-04）：按组翻页，附模板与三组计数。
func (s *Service) ListMine(ctx context.Context, req *marketing.ListMineReq) (*marketing.ListMineResp, error) {
	limit := int(req.GetLimit())
	if limit <= 0 || limit > 48 {
		return nil, errs.InvalidField("limit", "每页条数须在 1–48")
	}
	where, ok := mineGroups[req.GetStatus()]
	if !ok {
		return nil, errs.InvalidField("status", "券状态不合法")
	}
	query := `SELECT ` + templateColumns + `, c.id, c.template_id, c.status, c.lock_trade_no, c.used_order_no, c.expires_at, ` + mineCount + `
FROM user_coupon c JOIN coupon_template t ON t.id=c.template_id WHERE c.user_id=? AND ` + where
	args := []any{req.GetUserId()}
	if req.GetCursor() != "" {
		cursor, err := strconv.ParseInt(req.GetCursor(), 10, 64)
		if err != nil {
			return nil, errs.InvalidField("cursor", "游标不合法")
		}
		query += ` AND c.id < ?`
		args = append(args, cursor)
	}
	query += ` ORDER BY c.id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("marketing: 查询我的券: %w", err)
	}
	defer rows.Close()
	items := []*marketing.MyCoupon{}
	for rows.Next() {
		item := &marketing.MyCoupon{Coupon: &marketing.UserCoupon{}}
		c := item.Coupon
		var lock, used sql.NullString
		var exp time.Time
		if item.Template, err = scanTemplate(rows, &c.Id, &c.TemplateId, &c.Status, &lock, &used, &exp, &item.Mine); err != nil {
			return nil, err
		}
		c.LockTradeNo, c.UsedOrderNo = nullPtr(lock), nullPtr(used)
		c.ExpiresAtMs = exp.UnixMilli()
		if req.GetStatus() == "expired" {
			c.Status = "expired"
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	resp := &marketing.ListMineResp{Items: items, Counts: &marketing.CouponCounts{}}
	if len(items) > limit {
		resp.HasMore = true
		next := fmt.Sprint(items[limit-1].GetCoupon().GetId())
		resp.NextCursor = &next
		resp.Items = items[:limit]
	}
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(`+mineGroups["unused"]+`),0), COALESCE(SUM(`+mineGroups["used"]+`),0), COALESCE(SUM(`+mineGroups["expired"]+`),0)
FROM user_coupon c WHERE c.user_id=?`, req.GetUserId()).Scan(&resp.Counts.Unused, &resp.Counts.Used, &resp.Counts.Expired)
	if err != nil {
		return nil, fmt.Errorf("marketing: 统计我的券: %w", err)
	}
	return resp, nil
}

// Lock 按 trade_no 幂等锁定券：重入校验集合一致并返回已锁集合；首次才选券。
func (s *Service) Lock(ctx context.Context, req *marketing.LockReq) (*marketing.LockResp, error) {
	if req.IsSetCouponIds() && len(req.GetCouponIds()) != len(req.GetTemplateIds()) {
		return nil, errs.InvalidField("coupon_ids", "须与 template_ids 一一对应")
	}
	shops := map[int64]*marketing.LockShop{}
	for _, shop := range req.GetShops() {
		if shop.GetCouponId() <= 0 || shops[shop.GetCouponId()] != nil {
			return nil, errs.InvalidField("shops", "店铺券重复或不合法")
		}
		shops[shop.GetCouponId()] = shop
	}
	var locked []int64
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		// 1. 该 trade 已有锁记录：校验幂等集合后原样返回。
		rows, err := tx.QueryContext(ctx, `SELECT id, template_id FROM user_coupon WHERE lock_trade_no=? AND user_id=? ORDER BY id`, req.GetTradeNo(), req.GetUserId())
		if err != nil {
			return err
		}
		var existingTpls []int64
		for rows.Next() {
			var id, tpl int64
			if err := rows.Scan(&id, &tpl); err != nil {
				rows.Close()
				return err
			}
			locked = append(locked, id)
			existingTpls = append(existingTpls, tpl)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if len(locked) > 0 {
			if !sameMultiset(existingTpls, req.GetTemplateIds()) || req.IsSetCouponIds() && !sameMultiset(locked, req.GetCouponIds()) {
				return errs.IdempotencyReused
			}
			return nil
		}
		// 2. 首次：指定了 coupon_ids 就锁这几张（须属于该用户、模板一致、unused 且未过期）；
		// 否则按 template_id 逐个选最早过期的一张未过期 unused 券。
		for i, tpl := range req.GetTemplateIds() {
			// 与试算使用同一规则，并锁住模板行，避免范围与锁券之间发生变化。
			t, err := scanTemplate(tx.QueryRowContext(ctx, `SELECT `+templateColumns+` FROM coupon_template t WHERE t.id=? FOR SHARE`, tpl))
			if errors.Is(err, sql.ErrNoRows) {
				return errs.Business("COUPON_UNAVAILABLE", "部分券不可用")
			}
			if err != nil {
				return err
			}
			in := t.GetInput()
			query := `SELECT id FROM user_coupon
WHERE user_id=? AND template_id=? AND status='unused' AND expires_at > UTC_TIMESTAMP(3)`
			args := []any{req.GetUserId(), tpl}
			if req.IsSetCouponIds() {
				query += ` AND id=? FOR UPDATE`
				args = append(args, req.GetCouponIds()[i])
			} else {
				query += ` ORDER BY expires_at, id LIMIT 1 FOR UPDATE SKIP LOCKED`
			}
			var id int64
			err = tx.QueryRowContext(ctx, query, args...).Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				return errs.Business("COUPON_UNAVAILABLE", "部分券不可用")
			}
			if err != nil {
				return err
			}
			if in.GetIssuer() == "shop" {
				shop := shops[id]
				if req.IsSetShops() || len(in.GetProductIds()) > 0 {
					if shop == nil || shop.GetShopId() != in.GetShopId() || !slices.Equal(in.GetProductIds(), shop.GetProductIds()) {
						return errs.Business("COUPON_UNAVAILABLE", "店铺券适用范围已变化")
					}
					c := heldCoupon{kind: in.GetType(), threshold: in.GetThresholdCents(), value: in.GetValue(), maxDiscountCents: in.GetMaxDiscountCents(), productIDs: in.GetProductIds()}
					var total, eligible, discount int64
					for _, item := range shop.GetItems() {
						amount, part := item.GetAmountCents(), item.GetShopDiscountCents()
						if amount < 0 || part < 0 || part > amount {
							return errs.InvalidField("shops", "商品金额或优惠不合法")
						}
						total += amount
						if c.appliesTo(item.GetSpuId()) {
							eligible += amount
						} else if part != 0 {
							return errs.Business("COUPON_UNAVAILABLE", "店铺券不可用于该商品")
						}
						discount += part
					}
					if total <= 0 || discount <= 0 || discount != c.discount(eligible, max(0, eligible-total+1)) {
						return errs.Business("COUPON_UNAVAILABLE", "店铺券金额已变化")
					}
				}
			} else if shops[id] != nil {
				return errs.Business("COUPON_UNAVAILABLE", "店铺券不合法")
			}
			res, err := tx.ExecContext(ctx, `UPDATE user_coupon SET status='locked', lock_trade_no=?, lock_expires_at=UTC_TIMESTAMP(3) + INTERVAL ? MINUTE, updated_at=UTC_TIMESTAMP(3)
WHERE id=? AND status='unused'`, req.GetTradeNo(), int(lockWindow/time.Minute), id)
			if err != nil {
				return err
			}
			n, err := store.Affected(res, nil)
			if err != nil {
				return err
			}
			if n != 1 {
				return errs.Conflict("locked")
			}
			locked = append(locked, id)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &marketing.LockResp{LockedIds: locked}, nil
}

func sameMultiset(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	count := map[int64]int{}
	for _, v := range a {
		count[v]++
	}
	for _, v := range b {
		count[v]--
		if count[v] < 0 {
			return false
		}
	}
	return true
}

// Consume 支付成功核销：locked → used；已 used 幂等，无锁记录说明已被关单解锁则冲突。
func (s *Service) Consume(ctx context.Context, req *marketing.ByTradeReq) (*marketing.Empty, error) {
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE user_coupon SET status='used', used_order_no=lock_trade_no, lock_expires_at=NULL, updated_at=UTC_TIMESTAMP(3)
WHERE lock_trade_no=? AND status='locked'`, req.GetTradeNo())
		if err != nil {
			return err
		}
		n, err := store.Affected(res, nil)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		// 0 行：已 used 幂等；否则该 trade 的券已被解锁/不存在，拒绝避免券被重复使用。
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_coupon WHERE used_order_no=?`, req.GetTradeNo()).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return nil
		}
		return errs.Conflict("unlocked")
	})
	if err != nil {
		return nil, fmt.Errorf("marketing: 核销券: %w", err)
	}
	return &marketing.Empty{}, nil
}

// Unlock 关单解锁：locked → unused；已无锁记录幂等，但不得把已核销券恢复。
func (s *Service) Unlock(ctx context.Context, req *marketing.ByTradeReq) (*marketing.Empty, error) {
	err := store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE user_coupon SET status='unused', lock_trade_no='', lock_expires_at=NULL, updated_at=UTC_TIMESTAMP(3)
WHERE lock_trade_no=? AND status='locked'`, req.GetTradeNo())
		if err != nil {
			return err
		}
		n, err := store.Affected(res, nil)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
		var used int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_coupon WHERE used_order_no=?`, req.GetTradeNo()).Scan(&used); err != nil {
			return err
		}
		if used > 0 {
			return errs.Conflict("used")
		}
		return nil // 无锁记录：幂等成功
	})
	if err != nil {
		return nil, fmt.Errorf("marketing: 解锁券: %w", err)
	}
	return &marketing.Empty{}, nil
}

type OrderStateReader interface {
	TradeState(context.Context, string) (string, error)
}

// ReclaimExpiredLocks 仅根据订单不可逆终态回收或核销过期锁。
func (s *Service) ReclaimExpiredLocks(ctx context.Context) (int64, error) {
	if s.Orders == nil {
		return 0, errs.Degraded("coupon_order_state")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT lock_trade_no FROM user_coupon WHERE status='locked' AND lock_expires_at < UTC_TIMESTAMP(3) ORDER BY lock_trade_no LIMIT 100`)
	if err != nil {
		return 0, err
	}
	var trades []string
	for rows.Next() {
		var trade string
		if err := rows.Scan(&trade); err != nil {
			return 0, errors.Join(err, rows.Close())
		}
		trades = append(trades, trade)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	var count int64
	for _, trade := range trades {
		state, err := s.Orders.TradeState(ctx, trade)
		if err != nil {
			return count, fmt.Errorf("marketing: 查询锁券订单: %w", err)
		}
		if state == "pending_payment" {
			if _, err := s.db.ExecContext(ctx, `UPDATE user_coupon SET lock_expires_at=UTC_TIMESTAMP(3)+INTERVAL 1 MINUTE WHERE lock_trade_no=? AND status='locked' AND lock_expires_at < UTC_TIMESTAMP(3)`, trade); err != nil {
				return count, err
			}
			continue
		}
		var query string
		switch state {
		case "paid":
			query = `UPDATE user_coupon SET status='used', used_order_no=lock_trade_no, lock_expires_at=NULL, updated_at=UTC_TIMESTAMP(3) WHERE lock_trade_no=? AND status='locked' AND lock_expires_at < UTC_TIMESTAMP(3)`
		case "closed", "cancelled", "failed":
			query = `UPDATE user_coupon SET status=IF(expires_at > UTC_TIMESTAMP(3), 'unused', 'expired'), lock_trade_no='', lock_expires_at=NULL, updated_at=UTC_TIMESTAMP(3) WHERE lock_trade_no=? AND status='locked' AND lock_expires_at < UTC_TIMESTAMP(3)`
		default:
			return count, fmt.Errorf("marketing: 订单状态未确认: %s", state)
		}
		n, err := store.Affected(s.db.ExecContext(ctx, query, trade))
		if err != nil {
			return count, err
		}
		count += n
	}
	return count, nil
}

func nullPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	s := v.String
	return &s
}
