package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
	"golang.org/x/sync/errgroup"
)

// flashTransferBudget 单轮内每个活动连续转运的时间上限；读空或到时即止，剩余留给下一轮（每秒一轮）。
var flashTransferBudget = 8 * time.Second

// flashJobWorkers 单轮并行处理的活动数上限，限制数据库与 Redis 连接占用。
const flashJobWorkers = 8
const flashJobPageSize = 100

var snapshotScript = redis.NewScript(`
local function bad(reason)
  redis.call('HSET',KEYS[1],'state','frozen')
  return {'frozen',reason,'0','0','0'}
end
local budget=tonumber(redis.call('HGET',KEYS[1],'budget'))
local stock=tonumber(redis.call('GET',KEYS[2]))
if not budget or not stock or budget ~= tonumber(ARGV[1]) then return bad('MISSING_STATE') end
local records=redis.call('HGETALL',KEYS[4]); local held=0; local users={}; local decoded={}
for i=1,#records,2 do
  local rid=records[i]; local ok,p=pcall(cjson.decode,records[i+1])
  if not ok or type(p) ~= 'table' or p.reservation_id ~= rid or
     p.activity_sku_id ~= ARGV[4] or p.sku_id ~= ARGV[5] or p.shop_id ~= ARGV[6] or
     type(p.user_id) ~= 'string' or type(p.address_id) ~= 'string' or p.flash_price_cents ~= ARGV[7] or
     p.stock_source ~= 'flash' or p.payment_timeout_seconds ~= 300 or
     type(p.qty) ~= 'number' or p.qty < 1 or p.qty % 1 ~= 0 then
    return bad('RECORD_INVALID')
  end
  decoded[rid]=p
  local state=redis.call('HGET',KEYS[5],rid)
  if state == 'held' then
    held=held+p.qty; users[p.user_id]=(users[p.user_id] or 0)+p.qty
  elseif state ~= 'released' then return bad('RESERVATION_STATE') end
end
if stock < 0 or stock+held ~= budget then return bad('STOCK_EQUATION') end
local bought=redis.call('HGETALL',KEYS[3])
for i=1,#bought,2 do
  if tonumber(bought[i+1]) ~= (users[bought[i]] or 0) then return bad('BUYER_EQUATION') end
  users[bought[i]]=nil
end
for _,qty in pairs(users) do if qty ~= 0 then return bad('BUYER_MISSING') end end
local known=cjson.decode(ARGV[2])
for rid,v in pairs(known) do
  local p=decoded[rid]; local state=redis.call('HGET',KEYS[5],rid)
  if not p or p.user_id ~= v.uid or p.address_id ~= v.address or p.qty ~= v.qty or (v.state ~= 'either' and state ~= v.state) then return bad('DURABLE_RESERVATION_MISSING') end
end
if held < tonumber(ARGV[3]) then return bad('DURABLE_QUOTA_MISSING') end
return {redis.call('HGET',KEYS[1],'state'),'OK',tostring(stock),tostring(held),tostring(#records/2)}
`)

type flashSnapshot struct {
	status    string
	reason    string
	remaining int64
	held      int64
	records   int64
	durable   int64
	queued    int64
}

func (f *Flash) snapshot(ctx context.Context, tx *sql.Tx, v *marketing.FlashActivity) (flashSnapshot, error) {
	rows, err := tx.QueryContext(ctx, `SELECT reservation_id,user_id,address_id,qty,status,release_pending FROM flash_reservation WHERE act_sku_id=?`, v.Id)
	if err != nil {
		return flashSnapshot{}, err
	}
	type expected struct {
		UID     string `json:"uid"`
		Address string `json:"address"`
		Qty     int32  `json:"qty"`
		State   string `json:"state"`
	}
	known := map[string]expected{}
	var durable, queued int64
	for rows.Next() {
		var rid, status string
		var uid, address int64
		var qty int32
		var pending bool
		if err := rows.Scan(&rid, &uid, &address, &qty, &status, &pending); err != nil {
			return flashSnapshot{}, errors.Join(err, rows.Close())
		}
		state := "held"
		if status == "failed" || status == "closed" {
			state = "released"
		}
		if pending {
			state = "either"
		}
		if status == "queued" || status == "created" {
			queued++
		}
		if status == "queued" || status == "created" || status == "paid" {
			durable += int64(qty)
		}
		known[rid] = expected{strconv.FormatInt(uid, 10), strconv.FormatInt(address, 10), qty, state}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return flashSnapshot{}, err
	}
	if durable != int64(v.Reserved) {
		return flashSnapshot{}, fmt.Errorf("marketing: 数据库活动配额不一致: reserved=%d actual=%d", v.Reserved, durable)
	}
	encoded, err := json.Marshal(known)
	if err != nil {
		return flashSnapshot{}, err
	}
	result, err := snapshotScript.Run(ctx, f.rdb, f.keys(v.Id), int64(v.Input.Total)-safety(v.Input.Total), string(encoded), durable,
		strconv.FormatInt(v.Id, 10), strconv.FormatInt(v.Input.SkuId, 10), strconv.FormatInt(v.Input.ShopId, 10), strconv.FormatInt(v.Input.FlashPriceCents, 10)).StringSlice()
	if err != nil {
		return flashSnapshot{}, err
	}
	remaining, err := strconv.ParseInt(result[2], 10, 64)
	if err != nil {
		return flashSnapshot{}, err
	}
	held, err := strconv.ParseInt(result[3], 10, 64)
	if err != nil {
		return flashSnapshot{}, err
	}
	records, err := strconv.ParseInt(result[4], 10, 64)
	if err != nil {
		return flashSnapshot{}, err
	}
	return flashSnapshot{result[0], result[1], remaining, held, records, int64(len(known)), queued}, nil
}

// ReconcileFlash 在活动行锁和 Redis 原子快照内核对剩余、占用、逐预约与买家计数。
// 发现缺失时冻结入口并写告警 outbox，不从数据库重建可售而放大已丢失的 Redis 库存。
func (f *Flash) ReconcileFlash(ctx context.Context, id int64) (*marketing.FlashWarmupStatus, error) {
	var result *marketing.FlashWarmupStatus
	froze := ""
	err := store.Tx(ctx, f.db, func(tx *sql.Tx) error {
		v, _, _, err := f.activity(ctx, tx, id, true)
		if err != nil {
			return err
		}
		result = &marketing.FlashWarmupStatus{Status: v.Status}
		if v.Status != "active" && v.Status != "frozen" {
			return nil
		}
		snap, err := f.snapshot(ctx, tx, v)
		if err != nil {
			return err
		}
		result.Remaining = snap.remaining
		result.Pending = snap.queued + snap.records - snap.durable
		if snap.status == "frozen" && snap.reason == "OK" {
			snap.reason = "REDIS_FROZEN"
		}
		if snap.reason != "OK" {
			result.Status = "frozen"
			if v.Status != "frozen" {
				froze = snap.reason
				return f.freeze(ctx, tx, id, snap.reason)
			}
		}
		return nil
	})
	if err == nil && froze != "" {
		f.log.ErrorContext(ctx, "秒杀活动已冻结", "activity_sku_id", id, "reason", froze)
	}
	return result, err
}

// freeze 在活动行锁内把活动落库为冻结并写冻结告警 outbox；调用方负责先关闭 Redis 入口、提交后记 Error 日志。
func (f *Flash) freeze(ctx context.Context, tx *sql.Tx, id int64, reason string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE flash_activity_sku SET status='frozen' WHERE id=?`, id); err != nil {
		return err
	}
	_, err := f.events.Add(ctx, tx, outbox.Event{Topic: "vc_flash", Tag: "frozen", Type: "flashsale.frozen", Data: map[string]string{"activity_sku_id": strconv.FormatInt(id, 10), "reason": reason}})
	return err
}

// freezeStream 预约流缺失或快照不一致时关闭入口并保留消息，等待人工核对。
func (f *Flash) freezeStream(ctx context.Context, id int64, reason string) error {
	froze := false
	err := store.Tx(ctx, f.db, func(tx *sql.Tx) error {
		v, _, _, err := f.activity(ctx, tx, id, true)
		if err != nil || v.Status != "active" {
			return err
		}
		if err := f.rdb.HSet(ctx, f.keys(id)[0], "state", "frozen").Err(); err != nil {
			return err
		}
		froze = true
		return f.freeze(ctx, tx, id, reason)
	})
	if err == nil && froze {
		f.log.ErrorContext(ctx, "秒杀活动已冻结", "activity_sku_id", id, "reason", reason)
	}
	return err
}

func (s *Service) GetFlashWarmupStatus(ctx context.Context, req *marketing.ByIdReq) (*marketing.FlashWarmupStatus, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	return f.ReconcileFlash(ctx, req.Id)
}

// EndFlash 封入口并等待预约转运及订单终态，登记归还意图后由独立补偿任务执行。
func (f *Flash) EndFlash(ctx context.Context, id int64) error {
	return store.Tx(ctx, f.db, func(tx *sql.Tx) error {
		v, _, end, err := f.activity(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if time.Now().Before(end) {
			return errs.Business("SESSION_NOT_ENDED", "场次尚未结束")
		}
		if v.Status == "ended" || v.Status == "returning" {
			return nil
		}
		if v.Status == "allocating" {
			return errs.IdempotencyInFlight
		}
		if v.Status == "active" || v.Status == "frozen" {
			if err := f.rdb.HSet(ctx, f.keys(id)[0], "state", "closed").Err(); err != nil {
				return err
			}
			snap, err := f.snapshot(ctx, tx, v)
			if err != nil {
				return err
			}
			if snap.reason != "OK" {
				return fmt.Errorf("marketing: 结束对账不通过: %s", snap.reason)
			}
			var pending int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM flash_reservation WHERE act_sku_id=? AND release_pending=TRUE`, id).Scan(&pending); err != nil {
				return err
			}
			if snap.records != snap.durable || snap.queued != 0 || pending != 0 {
				return errs.IdempotencyInFlight
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE flash_activity_sku SET decision=IF(status='pending','rejected',decision), reject_reason=IF(status='pending','场次结束前未获审核',reject_reason),status='returning' WHERE id=?`, id)
		return err
	})
}

// RunFlashJobs 由 root 定时调用（每秒）；消费和定时运行不隐式创建后台协程。
// 各活动并行处理（并发上限 flashJobWorkers），错误按活动隔离：一个活动出错不影响其他活动，整轮结束汇总返回。
func (s *Service) RunFlashJobs(ctx context.Context, consumer string) error {
	f, err := s.flashBackend()
	if err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT a.id FROM flash_activity_sku a JOIN flash_session s ON a.session_id=s.id
WHERE a.id>? AND a.status IN ('pending','approved','active','frozen') AND s.start_at<=UTC_TIMESTAMP(3)+INTERVAL 10 MINUTE ORDER BY a.id LIMIT ?`, s.flashJobAfterID, flashJobPageSize+1)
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
	// 下一轮从本批末尾继续，活动失败时也轮询后面的活动。
	s.flashJobAfterID = 0
	if len(ids) > flashJobPageSize {
		ids = ids[:flashJobPageSize]
		s.flashJobAfterID = ids[len(ids)-1]
	}
	results := make([]error, len(ids))
	var group errgroup.Group
	group.SetLimit(flashJobWorkers)
	for i, id := range ids {
		group.Go(func() error {
			if err := s.flashJob(ctx, f, id, consumer); err != nil {
				results[i] = fmt.Errorf("marketing: 秒杀活动 %d: %w", id, err)
			}
			return nil
		})
	}
	group.Wait()
	return errors.Join(results...)
}

// flashJob 处理单个活动：预热；进行中先对账（发现缺失即冻结入口），再按批连续转运到读空或用满 flashTransferBudget，
// 核实排队过久的预约，然后回补；场次结束后归还。
// 结束归还仍在等待预约转运或订单终态时返回“处理中”，计入本轮汇总错误。
func (s *Service) flashJob(ctx context.Context, f *Flash, id int64, consumer string) error {
	v, _, end, err := f.activity(ctx, s.db, id, false)
	if err != nil {
		return err
	}
	if v.Status == "approved" && time.Now().Before(end) {
		if _, err := s.WarmupFlash(ctx, &marketing.ByIdReq{Id: id}); err != nil {
			return err
		}
	}
	if v.Status == "active" || v.Status == "frozen" {
		if _, err := f.ReconcileFlash(ctx, id); err != nil {
			return err
		}
		var transferErr error
		for deadline := time.Now().Add(flashTransferBudget); time.Now().Before(deadline); {
			n, err := f.TransferFlash(ctx, id, consumer, 100)
			if err != nil {
				if redis.HasErrorPrefix(err, "NOGROUP") {
					err = errors.Join(err, f.freezeStream(ctx, id, "STREAM_MISSING"))
				}
				transferErr = err
				break
			}
			if n == 0 {
				break
			}
		}
		if err := errors.Join(transferErr, s.settleStaleQueued(ctx, f, id), f.ReleasePending(ctx, id)); err != nil {
			return err
		}
	}
	if !time.Now().Before(end) {
		return f.EndFlash(ctx, id)
	}
	return nil
}

// settleStaleQueued 兜底排队超过 2 分钟的预约：订单侧 reserved 消息重试耗尽进死信后，created/failed 都不会再来。
// 按预约号向订单服务核实：已建单或已失败按对应结果推进；订单服务没有处理过则重发 reserved（同一预约号，订单侧幂等），
// 每条每 2 分钟最多核实一次；排队超过 10 分钟订单服务仍未处理记 Error 告警。
func (s *Service) settleStaleQueued(ctx context.Context, f *Flash, id int64) error {
	rows, err := f.db.QueryContext(ctx, `SELECT reservation_id,user_id,address_id,qty,created_at<UTC_TIMESTAMP(3)-INTERVAL 10 MINUTE FROM flash_reservation
		WHERE act_sku_id=? AND status='queued' AND created_at<UTC_TIMESTAMP(3)-INTERVAL 2 MINUTE AND (checked_at IS NULL OR checked_at<UTC_TIMESTAMP(3)-INTERVAL 2 MINUTE) LIMIT 100`, id)
	if err != nil {
		return err
	}
	var stale []flashPayload
	var overdue []bool
	for rows.Next() {
		p := flashPayload{ActivitySKUID: id, StockSource: "flash", PaymentTimeoutSeconds: 300}
		var late bool
		if err := rows.Scan(&p.ReservationID, &p.UserID, &p.AddressID, &p.Qty, &late); err != nil {
			return errors.Join(err, rows.Close())
		}
		stale = append(stale, p)
		overdue = append(overdue, late)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for i, p := range stale {
		o, err := f.orders.FlashOutcome(ctx, p.ReservationID, p.UserID)
		if err != nil {
			return err
		}
		err = store.Tx(ctx, f.db, func(tx *sql.Tx) error {
			if o.Status == "created" {
				if err := lockOrderResult(ctx, tx, o.TradeNo); err != nil {
					return err
				}
			}
			v, _, _, err := f.activity(ctx, tx, id, true)
			if err != nil {
				return err
			}
			switch o.Status {
			case "created", "failed":
				return s.flashResult(ctx, tx, id, "flashsale."+o.Status, orderEvent{TradeNo: o.TradeNo, ReservationID: p.ReservationID, Reason: o.Reason})
			case "unknown":
				p.SKUID, p.ShopID, p.PriceCents = v.Input.SkuId, v.Input.ShopId, v.Input.FlashPriceCents
				if _, err := f.events.Add(ctx, tx, outbox.Event{Topic: "vc_flash", Tag: "reserved", Type: "flashsale.reserved", Data: p}); err != nil {
					return err
				}
				_, err = tx.ExecContext(ctx, `UPDATE flash_reservation SET checked_at=UTC_TIMESTAMP(3) WHERE reservation_id=?`, p.ReservationID)
				return err
			}
			return fmt.Errorf("marketing: 订单服务返回的秒杀结局不合法: %+v", o)
		})
		if err != nil {
			return fmt.Errorf("marketing: 核实秒杀预约 %s: %w", p.ReservationID, err)
		}
		if o.Status == "unknown" && overdue[i] {
			f.log.ErrorContext(ctx, "秒杀预约排队超过 10 分钟订单服务仍未处理，已重发 reserved", "activity_sku_id", id, "reservation_id", p.ReservationID)
		}
	}
	return nil
}
