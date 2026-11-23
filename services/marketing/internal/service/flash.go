package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
)

// FlashInventory 以活动 SKU 为划拨幂等键；参数变化必须冲突，未知结果用原键重试。
// Allocate 必须验证店铺归属并原子扣普通可售、建立活动库存；Close 必须拒绝待定建单，
// 原子关闭活动闸门并归还未售数，重复调用返回相同结算。营销不访问库存数据库。
type FlashInventory interface {
	Allocate(context.Context, FlashAllocation) error
	Close(context.Context, int64) (FlashClosure, error)
}

type FlashAllocation struct {
	ActivitySKUID int64
	SKUID         int64
	ShopID        int64
	Total         int32
}

type FlashClosure struct {
	Sold     int32
	Returned int32
}

// FlashOrders 按预约号向订单服务核实秒杀建单结局：Status 为 created（带交易号）、failed（带原因）
// 或 unknown（订单服务没有处理过该预约）。
type FlashOrders interface {
	FlashOutcome(ctx context.Context, reservationID string, buyerID int64) (FlashOutcome, error)
}

type FlashOutcome struct {
	Status  string
	TradeNo string
	Reason  string
}

// FlashEligibility 校验地址归属、账号年龄、黑名单及设备/IP频率；失败不得签发资格。
type FlashEligibility interface {
	Check(context.Context, *marketing.FlashTokenReq) error
}

type Flash struct {
	db          *sql.DB
	ids         *idgen.Generator
	rdb         redis.UniversalClient
	inventory   FlashInventory
	orders      FlashOrders
	eligibility FlashEligibility
	events      *outbox.Writer
	prefix      string
	log         *slog.Logger

	transferAfterID int64 // 仅供串行的定时补偿使用，接任进程可从头重放
}

func NewFlash(db *sql.DB, ids *idgen.Generator, rdb redis.UniversalClient, inventory FlashInventory, orders FlashOrders, eligibility FlashEligibility, prefix string, log *slog.Logger) *Flash {
	return &Flash{db: db, ids: ids, rdb: rdb, inventory: inventory, orders: orders, eligibility: eligibility, events: outbox.NewWriter(ids, "marketing"), prefix: prefix, log: log}
}

func (f *Flash) keys(id int64) []string {
	base := f.prefix + "fs:{" + strconv.FormatInt(id, 10) + "}:"
	return []string{base + "meta", base + "stock", base + "bought", base + "records", base + "states", base + "stream"}
}

func (s *Service) flashBackend() (*Flash, error) {
	if s.Flash == nil {
		return nil, errs.Degraded("flash")
	}
	return s.Flash, nil
}

func (s *Service) CreateFlashSession(ctx context.Context, req *marketing.FlashSessionInput) (int64, error) {
	if req.GetRegisterDeadlineMs() <= time.Now().UnixMilli() || req.GetRegisterDeadlineMs() >= req.GetStartAtMs() || req.GetStartAtMs() >= req.GetEndAtMs() {
		return 0, errs.Invalid("场次时间或报名截止不合法")
	}
	if utf8.RuneCountInString(req.GetCampaignTitle()) > 80 || len(req.GetOperationId()) > 36 {
		return 0, errs.Invalid("活动名或请求号超长")
	}
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO flash_session (id,start_at,end_at,register_deadline,campaign_title,operation_id) VALUES (?,?,?,?,?,?)`, id,
		time.UnixMilli(req.StartAtMs).UTC(), time.UnixMilli(req.EndAtMs).UTC(), time.UnixMilli(req.RegisterDeadlineMs).UTC(), req.CampaignTitle, req.OperationId)
	return id, err
}

const flashSessionColumns = `id,start_at,end_at,register_deadline,campaign_title,operation_id`

func scanFlashSession(row interface{ Scan(...any) error }) (*marketing.FlashSession, error) {
	v := &marketing.FlashSession{Input: &marketing.FlashSessionInput{}}
	var start, end, deadline time.Time
	if err := row.Scan(&v.Id, &start, &end, &deadline, &v.Input.CampaignTitle, &v.Input.OperationId); err != nil {
		return nil, err
	}
	v.Input.StartAtMs, v.Input.EndAtMs, v.Input.RegisterDeadlineMs = start.UnixMilli(), end.UnixMilli(), deadline.UnixMilli()
	return v, nil
}

func (s *Service) GetFlashSession(ctx context.Context, req *marketing.ByIdReq) (*marketing.FlashSession, error) {
	v, err := scanFlashSession(s.db.QueryRowContext(ctx, `SELECT `+flashSessionColumns+` FROM flash_session WHERE id=?`, req.GetId()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	return v, err
}

func (s *Service) GetFlashSessionByOperation(ctx context.Context, req *marketing.ByOperationIdReq) (*marketing.FlashSession, error) {
	if err := validateOperationID(req.OperationId); err != nil {
		return nil, err
	}
	v, err := scanFlashSession(s.db.QueryRowContext(ctx, `SELECT `+flashSessionColumns+` FROM flash_session WHERE operation_id=?`, req.OperationId))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errs.NotFound
	}
	return v, err
}

func (s *Service) ListAdminFlashSessions(ctx context.Context, req *marketing.AdminPage) (*marketing.FlashSessions, error) {
	if req.GetOffset() < 0 || req.GetLimit() < 1 || req.GetLimit() > 100 {
		return nil, errs.Invalid("分页参数不合法")
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM flash_session`).Scan(&total); err != nil {
		return nil, err
	}
	sessions, err := s.flashSessions(ctx, ` ORDER BY start_at DESC,id DESC LIMIT ? OFFSET ?`, req.GetLimit(), req.GetOffset())
	if err != nil {
		return nil, err
	}
	sessions.Total = &total
	return sessions, nil
}

func (s *Service) ListFlashSessions(ctx context.Context, _ *marketing.Empty) (*marketing.FlashSessions, error) {
	return s.flashSessions(ctx, ` WHERE end_at > UTC_TIMESTAMP(3) ORDER BY start_at,id LIMIT 100`)
}

func (s *Service) flashSessions(ctx context.Context, filter string, args ...any) (*marketing.FlashSessions, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+flashSessionColumns+` FROM flash_session`+filter, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []*marketing.FlashSession{}
	for rows.Next() {
		v, err := scanFlashSession(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, v)
	}
	return &marketing.FlashSessions{Items: items}, rows.Err()
}

func (f *Flash) activity(ctx context.Context, q store.Querier, id int64, lock bool) (*marketing.FlashActivity, time.Time, time.Time, error) {
	v := &marketing.FlashActivity{Input: &marketing.FlashRegistration{}}
	var start, end time.Time
	query := `SELECT a.id,a.session_id,a.sku_id,a.shop_id,a.flash_price_cents,a.total,a.per_user_limit,a.status,a.reserved,s.start_at,s.end_at FROM flash_activity_sku a JOIN flash_session s ON s.id=a.session_id WHERE a.id=?`
	if lock {
		query += ` FOR UPDATE`
	}
	err := q.QueryRowContext(ctx, query, id).Scan(&v.Id, &v.Input.SessionId, &v.Input.SkuId, &v.Input.ShopId, &v.Input.FlashPriceCents, &v.Input.Total, &v.Input.PerUserLimit, &v.Status, &v.Reserved, &start, &end)
	if errors.Is(err, sql.ErrNoRows) {
		err = errs.NotFound
	}
	return v, start, end, err
}

func (s *Service) RegisterFlash(ctx context.Context, req *marketing.FlashRegistration) (int64, error) {
	f, err := s.flashBackend()
	if err != nil {
		return 0, err
	}
	if f.inventory == nil {
		return 0, errs.Degraded("flash_inventory")
	}
	if req.SessionId <= 0 || req.SkuId <= 0 || req.ShopId <= 0 || req.FlashPriceCents <= 0 || req.Total <= 0 || req.PerUserLimit <= 0 || req.PerUserLimit > req.Total {
		return 0, errs.Invalid("秒杀报名参数不合法")
	}
	id, err := s.ids.Next()
	if err != nil {
		return 0, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		var deadline time.Time
		if err := tx.QueryRowContext(ctx, `SELECT register_deadline FROM flash_session WHERE id=? FOR UPDATE`, req.SessionId).Scan(&deadline); errors.Is(err, sql.ErrNoRows) {
			return errs.NotFound
		} else if err != nil {
			return err
		}
		var existing int64
		var status string
		var shopRequest sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT id,status,request_id FROM flash_activity_sku WHERE session_id=? AND sku_id=? ORDER BY id DESC LIMIT 1 FOR UPDATE`, req.SessionId, req.SkuId).Scan(&existing, &status, &shopRequest)
		if err == nil && shopRequest.Valid {
			return errs.Conflict(status)
		}
		if err == nil && status != "rejected" {
			v, _, _, err := f.activity(ctx, tx, existing, false)
			if err != nil {
				return err
			}
			if *v.Input != *req {
				return errs.IdempotencyReused
			}
			id = existing
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !time.Now().Before(deadline) {
			return errs.Business("REGISTRATION_ENDED", "报名已截止")
		}
		if err == nil {
			// 被库存服务拒绝过的报名可以重新报名（参数可改）：拒绝时库存侧没有建活动池，沿用原活动号重新划拨。
			id = existing
			_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET shop_id=?,flash_price_cents=?,total=?,per_user_limit=?,status='allocating',reason='' WHERE id=?`, req.ShopId, req.FlashPriceCents, req.Total, req.PerUserLimit, id)
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO flash_activity_sku (id,session_id,sku_id,shop_id,flash_price_cents,total,per_user_limit,status) VALUES (?,?,?,?,?,?,?,'allocating')`, id, req.SessionId, req.SkuId, req.ShopId, req.FlashPriceCents, req.Total, req.PerUserLimit)
		return err
	})
	if err != nil {
		return 0, err
	}
	err = f.resumeTransfer(ctx, id)
	return id, err
}

func (f *Flash) resumeTransfer(ctx context.Context, id int64) error {
	v, _, _, err := f.activity(ctx, f.db, id, false)
	if err != nil {
		return err
	}
	if f.inventory == nil {
		return errs.Degraded("flash_inventory")
	}
	switch v.Status {
	case "allocating":
		// 划拨在活动行锁内进行，同一活动的并发续跑排队：不会出现一路被拒绝标成 rejected、另一路（补货后）划拨成功，
		// 普通库存被活动池占住却无人归还。不可重试的业务拒绝（可售不足、店铺不符、参数不合法）转终态 rejected，
		// 并把业务错误返回调用方；超时等可重试错误保持 allocating，由定时任务用同一活动号续跑。
		var rejected *errs.Error
		err = store.Tx(ctx, f.db, func(tx *sql.Tx) error {
			// 只锁活动行（不锁场次行）；参数可能已被重新报名改过，在锁内重读。
			a := FlashAllocation{ActivitySKUID: id}
			var status string
			if err := tx.QueryRowContext(ctx, `SELECT sku_id,shop_id,total,status FROM flash_activity_sku WHERE id=? FOR UPDATE`, id).Scan(&a.SKUID, &a.ShopID, &a.Total, &status); err != nil || status != "allocating" {
				return err
			}
			if err := f.inventory.Allocate(ctx, a); err != nil {
				e, ok := errs.As(err)
				if !ok || e.Retryable || e.Status >= 500 {
					return fmt.Errorf("marketing: 划拨活动库存: %w", err)
				}
				rejected = e
				_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET status='rejected',reason=? WHERE id=?`, e.Code, id)
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET status='pending' WHERE id=?`, id)
			return err
		})
		if err == nil && rejected != nil {
			err = fmt.Errorf("marketing: 库存服务拒绝划拨: %w", rejected)
		}
	case "returning":
		result, e := f.inventory.Close(ctx, id)
		if e != nil {
			return fmt.Errorf("marketing: 归还活动库存: %w", e)
		}
		if result.Sold != v.Reserved || result.Returned != v.Input.Total-v.Reserved {
			return fmt.Errorf("marketing: 库存结算不一致: sold=%d returned=%d", result.Sold, result.Returned)
		}
		_, err = f.db.ExecContext(ctx, `UPDATE flash_activity_sku SET status='ended' WHERE id=? AND status='returning'`, id)
	}
	return err
}

func (s *Service) DecideFlash(ctx context.Context, req *marketing.FlashDecision) (*marketing.FlashActivity, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	reason := strings.TrimSpace(req.GetReason())
	if utf8.RuneCountInString(reason) > 512 || (req.Approve && reason != "") {
		return nil, errs.InvalidField("reason", "审核原因不合法")
	}
	decision := "rejected"
	if req.Approve {
		decision = "approved"
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		v, start, _, err := f.activity(ctx, tx, req.Id, true)
		if err != nil {
			return err
		}
		var prior sql.NullString
		var oldReason string
		if err := tx.QueryRowContext(ctx, "SELECT decision,reject_reason FROM flash_activity_sku WHERE id=?", req.Id).Scan(&prior, &oldReason); err != nil {
			return err
		}
		if prior.Valid {
			if prior.String != decision || oldReason != reason {
				return errs.Conflict(v.Status)
			}
			return nil
		}
		if v.Status != "pending" {
			return errs.Conflict(v.Status)
		}
		status := "returning"
		if req.Approve {
			if !time.Now().Before(start) {
				return errs.Business("SESSION_STARTED", "场次已开始")
			}
			status = "approved"
		}
		_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET status=?,decision=?,reject_reason=? WHERE id=?`, status, decision, reason, req.Id)
		return err
	})
	if err != nil {
		return nil, err
	}
	if !req.Approve {
		if err := f.resumeTransfer(ctx, req.Id); err != nil {
			return nil, err
		}
	}
	v, _, _, err := f.activity(ctx, s.db, req.Id, false)
	return v, err
}

const flashActivityPageSize = 100

func (s *Service) ListFlashActivities(ctx context.Context, req *marketing.ByIdReq) (*marketing.FlashActivities, error) {
	return s.flashActivities(ctx, req.Id, 0, flashActivityPageSize)
}

func (s *Service) ListAdminFlashActivities(ctx context.Context, req *marketing.FlashActivityPage) (*marketing.FlashActivities, error) {
	if req.SessionId <= 0 || req.AfterId < 0 {
		return nil, errs.Invalid("场次或活动起点不合法")
	}
	return s.flashActivities(ctx, req.SessionId, req.AfterId, flashActivityPageSize+1)
}

func (s *Service) flashActivities(ctx context.Context, sessionID, afterID int64, limit int) (*marketing.FlashActivities, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM flash_activity_sku WHERE session_id=? AND id>? AND status IN ('approved','active','frozen') ORDER BY id LIMIT ?`, sessionID, afterID, limit)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	result := &marketing.FlashActivities{Items: []*marketing.FlashActivity{}}
	if len(ids) > flashActivityPageSize {
		result.NextAfterId = &ids[flashActivityPageSize-1]
		ids = ids[:flashActivityPageSize]
	}
	for _, id := range ids {
		v, _, _, err := f.activity(ctx, s.db, id, false)
		if err != nil {
			return nil, err
		}
		// 剩余名额：进行中以 Redis 可售数为准（允许与落库预约有秒级差）；未预热、已冻结或 Redis 可售数缺失
		// （对账任务会冻结该活动）时按落库预约计算，只影响这一个商品的展示。
		v.Budget = int64(v.Input.Total) - safety(v.Input.Total)
		v.Remaining = v.Budget - int64(v.Reserved)
		if v.Status == "active" {
			remaining, err := f.rdb.Get(ctx, f.keys(id)[1]).Int64()
			if err != nil && !errors.Is(err, redis.Nil) {
				return nil, fmt.Errorf("marketing: 读取秒杀可售数: %w", err)
			}
			if err == nil {
				v.Remaining = remaining
			}
		}
		result.Items = append(result.Items, v)
	}
	return result, nil
}

// ListMyFlashReservations 买家在这些活动商品上最近一次已落库的预约（秒杀会场展示“排队中/去付款”）。
func (s *Service) ListMyFlashReservations(ctx context.Context, req *marketing.MyFlashReservationsReq) (*marketing.MyFlashReservations, error) {
	if _, err := s.flashBackend(); err != nil {
		return nil, err
	}
	ids := req.GetActivitySkuIds()
	if req.GetUserId() <= 0 || len(ids) == 0 || len(ids) > 100 {
		return nil, errs.Invalid("预约查询参数不合法")
	}
	args := []any{req.GetUserId()}
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT act_sku_id,reservation_id,status,trade_no,reason,release_pending FROM flash_reservation
WHERE user_id=? AND act_sku_id IN (?`+strings.Repeat(",?", len(ids)-1)+`) ORDER BY created_at DESC, reservation_seq DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &marketing.MyFlashReservations{Items: []*marketing.MyFlashReservation{}}
	seen := map[int64]bool{}
	for rows.Next() {
		item := &marketing.MyFlashReservation{Reservation: &marketing.FlashReservation{}}
		r := item.Reservation
		var releasePending bool
		if err := rows.Scan(&item.ActivitySkuId, &r.ReservationId, &r.Status, &r.TradeNo, &r.Reason, &releasePending); err != nil {
			return nil, err
		}
		if seen[item.ActivitySkuId] {
			continue
		}
		seen[item.ActivitySkuId] = true
		if releasePending {
			r.Status = "releasing"
		}
		out.Items = append(out.Items, item)
	}
	return out, rows.Err()
}

func (s *Service) WarmupFlash(ctx context.Context, req *marketing.ByIdReq) (*marketing.Empty, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	err = store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		v, start, end, err := f.activity(ctx, tx, req.Id, true)
		if err != nil {
			return err
		}
		if time.Now().Before(start.Add(-10*time.Minute)) || !time.Now().Before(end) {
			return errs.Business("WARMUP_WINDOW", "不在预热时间内")
		}
		if v.Status != "approved" && v.Status != "active" {
			return errs.Conflict(v.Status)
		}
		if v.Status == "active" {
			state, err := f.rdb.HGet(ctx, f.keys(req.Id)[0], "state").Result()
			if err != nil {
				return fmt.Errorf("marketing: 已预热活动数据缺失: %w", err)
			}
			if state != "ready" {
				return errs.Conflict(state)
			}
			return nil
		}
		budget := int64(v.Input.Total) - safety(v.Input.Total)
		_, err = warmScript.Run(ctx, f.rdb, f.keys(req.Id), budget, start.UnixMilli(), end.UnixMilli(), v.Input.PerUserLimit).Result()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET status='active',warm_started=TRUE WHERE id=?`, req.Id)
		return err
	})
	return &marketing.Empty{}, err
}

func safety(total int32) int64 { return int64(total) / 100 }

// ResumeTransfers 重放已落库的划拨/归还意图；所有跨服务调用都复用活动幂等键。
func (f *Flash) ResumeTransfers(ctx context.Context) error {
	rows, err := f.db.QueryContext(ctx, `SELECT id FROM flash_activity_sku
WHERE id>? AND status IN ('allocating','returning') ORDER BY id LIMIT ?`, f.transferAfterID, flashJobPageSize+1)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return errors.Join(err, rows.Close())
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	// 有下一页就从本批末尾继续，即使本批全部失败；到尾后绕回重试低 ID。
	f.transferAfterID = 0
	if len(ids) > flashJobPageSize {
		ids = ids[:flashJobPageSize]
		f.transferAfterID = ids[len(ids)-1]
	}
	// 按活动隔离：一个活动的划拨或归还失败不挡住后面的活动，汇总返回。
	failures := make([]error, len(ids))
	var group errgroup.Group
	group.SetLimit(flashJobWorkers)
	for i, id := range ids {
		group.Go(func() error {
			if err := f.resumeTransfer(ctx, id); err != nil {
				failures[i] = fmt.Errorf("marketing: 秒杀活动 %d: %w", id, err)
			}
			return nil
		})
	}
	group.Wait()
	return errors.Join(failures...)
}
