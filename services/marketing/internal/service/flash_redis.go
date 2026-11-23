package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/redis/go-redis/v9"
)

var warmScript = redis.NewScript(`
if redis.call('EXISTS',KEYS[1]) == 1 then return 0 end
for i=2,6 do if redis.call('EXISTS',KEYS[i]) == 1 then return redis.error_reply('FLASH_PARTIAL_STATE') end end
redis.call('XGROUP','CREATE',KEYS[6],'marketing','0','MKSTREAM')
redis.call('SET',KEYS[2],ARGV[1])
redis.call('HSET',KEYS[1],'state','ready','budget',ARGV[1],'start',ARGV[2],'end',ARGV[3],'limit',ARGV[4])
return 1
`)

var tokenScript = redis.NewScript(`
local tm=redis.call('TIME'); local now=tonumber(tm[1])*1000+math.floor(tonumber(tm[2])/1000)
if redis.call('HGET',KEYS[1],'state') ~= 'ready' then return {'FROZEN'} end
if now < tonumber(redis.call('HGET',KEYS[1],'start')) or now >= tonumber(redis.call('HGET',KEYS[1],'end')) then return {'SESSION_CLOSED'} end
if tonumber(redis.call('HGET',KEYS[3],ARGV[1]) or '0') >= tonumber(redis.call('HGET',KEYS[1],'limit')) then return {'LIMIT_REACHED'} end
local prior=redis.call('GET',KEYS[7])
if prior then
  local p=cjson.decode(prior)
  if p.address ~= ARGV[2] then return {'TOKEN_ADDRESS_CONFLICT'} end
  return {'OK',p.token,tostring(p.expires)}
end
local expires=now+30000
redis.call('SET',KEYS[7],cjson.encode({token=ARGV[3],address=ARGV[2],expires=expires}),'PX',30000)
redis.call('SET',KEYS[8],ARGV[1]..':'..ARGV[2],'PX',30000)
return {'OK',ARGV[3],tostring(expires)}
`)

var reserveScript = redis.NewScript(`
local prior=redis.call('HGET',KEYS[4],ARGV[1])
if prior then
  if prior ~= ARGV[5] then return 'IDEMPOTENCY_KEY_REUSED' end
  return 'REPLAY'
end
local tm=redis.call('TIME'); local now=tonumber(tm[1])*1000+math.floor(tonumber(tm[2])/1000)
if redis.call('HGET',KEYS[1],'state') ~= 'ready' then return 'FROZEN' end
if now < tonumber(redis.call('HGET',KEYS[1],'start')) or now >= tonumber(redis.call('HGET',KEYS[1],'end')) then return 'SESSION_CLOSED' end
if redis.call('GET',KEYS[7]) ~= ARGV[2]..':'..ARGV[3] then return 'INVALID_TOKEN' end
local qty=tonumber(ARGV[4]); local bought=tonumber(redis.call('HGET',KEYS[3],ARGV[2]) or '0')
if bought+qty > tonumber(redis.call('HGET',KEYS[1],'limit')) then return 'LIMIT_REACHED' end
local stock=tonumber(redis.call('GET',KEYS[2]))
if not stock then return redis.error_reply('FLASH_STOCK_MISSING') end
if stock < qty then return 'SOLD_OUT' end
redis.call('XADD',KEYS[6],'*','rid',ARGV[1],'p',ARGV[5])
redis.call('DECRBY',KEYS[2],qty)
redis.call('HINCRBY',KEYS[3],ARGV[2],qty)
redis.call('HSET',KEYS[4],ARGV[1],ARGV[5])
redis.call('HSET',KEYS[5],ARGV[1],'held')
redis.call('DEL',KEYS[7],KEYS[8])
return 'QUEUED'
`)

var releaseScript = redis.NewScript(`
local state=redis.call('HGET',KEYS[5],ARGV[1])
if state == 'released' then return 0 end
if state ~= 'held' then return redis.error_reply('FLASH_RESERVATION_MISSING') end
local p=cjson.decode(redis.call('HGET',KEYS[4],ARGV[1]))
local stock=tonumber(redis.call('GET',KEYS[2]))
local bought=tonumber(redis.call('HGET',KEYS[3],p.user_id) or '0')
local budget=tonumber(redis.call('HGET',KEYS[1],'budget'))
if not stock or not budget or stock+p.qty > budget or bought < p.qty then return redis.error_reply('FLASH_RELEASE_MISMATCH') end
redis.call('INCRBY',KEYS[2],p.qty)
redis.call('HINCRBY',KEYS[3],p.user_id,-p.qty)
redis.call('HSET',KEYS[5],ARGV[1],'released')
return 1
`)

type flashPayload struct {
	ReservationID         string `json:"reservation_id"`
	ActivitySKUID         int64  `json:"activity_sku_id,string"`
	SKUID                 int64  `json:"sku_id,string"`
	ShopID                int64  `json:"shop_id,string"`
	UserID                int64  `json:"user_id,string"`
	AddressID             int64  `json:"address_id,string"`
	PriceCents            int64  `json:"flash_price_cents,string"`
	Qty                   int32  `json:"qty"`
	StockSource           string `json:"stock_source"`
	PaymentTimeoutSeconds int32  `json:"payment_timeout_seconds"`
}

func validToken(token string) bool {
	if len(token) != 64 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

func (s *Service) IssueFlashToken(ctx context.Context, req *marketing.FlashTokenReq) (*marketing.FlashToken, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	if req.ActivitySkuId <= 0 || req.UserId <= 0 || req.AddressId <= 0 || req.DeviceId == "" || len(req.DeviceId) > 128 || req.Ip == "" || len(req.Ip) > 64 {
		return nil, errs.Invalid("秒杀资格参数不合法")
	}
	if f.eligibility == nil {
		return nil, errs.Degraded("flash_eligibility")
	}
	v, start, end, err := f.activity(ctx, s.db, req.ActivitySkuId, false)
	if err != nil {
		return nil, err
	}
	if v.Status != "active" {
		return nil, flashUnavailable(v.Status, start, end)
	}
	if err := f.eligibility.Check(ctx, req); err != nil {
		return nil, err
	}
	var bytes [32]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(bytes[:])
	keys := f.keys(req.ActivitySkuId)
	base := keys[0][:len(keys[0])-4]
	keys = append(keys, base+"ut:"+strconv.FormatInt(req.UserId, 10), base+"tk:"+token)
	result, err := tokenScript.Run(ctx, f.rdb, keys, strconv.FormatInt(req.UserId, 10), strconv.FormatInt(req.AddressId, 10), token).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("marketing: 签发秒杀资格: %w", err)
	}
	if result[0] == "FROZEN" || result[0] == "SESSION_CLOSED" {
		return nil, flashUnavailable(v.Status, start, end)
	}
	if result[0] != "OK" {
		return nil, errs.Business(result[0], "秒杀资格不可用")
	}
	expires, err := strconv.ParseInt(result[2], 10, 64)
	if err != nil {
		return nil, err
	}
	return &marketing.FlashToken{Token: result[1], ExpiresAtMs: expires}, nil
}

func (s *Service) ReserveFlash(ctx context.Context, req *marketing.FlashReserveReq) (*marketing.FlashReservation, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	if req.ActivitySkuId <= 0 || req.UserId <= 0 || req.Qty <= 0 || !validToken(req.Token) {
		return nil, errs.Invalid("秒杀请求参数不合法")
	}
	v, start, end, err := f.activity(ctx, s.db, req.ActivitySkuId, false)
	if err != nil {
		return nil, err
	}
	// 已接受资格的原请求在冻结或结束后仍可查回，Lua 先比较完整快照再决定是否扣减。
	if v.Status != "active" && v.Status != "frozen" && v.Status != "returning" && v.Status != "ended" {
		return nil, flashUnavailable(v.Status, start, end)
	}
	keys := f.keys(req.ActivitySkuId)
	base := keys[0][:len(keys[0])-4]
	keys = append(keys, base+"tk:"+req.Token, base+"ut:"+strconv.FormatInt(req.UserId, 10))
	addressID, err := f.boundAddress(ctx, keys[3], keys[6], req)
	if err != nil {
		return nil, err
	}
	p := flashPayload{req.Token, v.Id, v.Input.SkuId, v.Input.ShopId, req.UserId, addressID, v.Input.FlashPriceCents, req.Qty, "flash", 300}
	payload, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	result, err := reserveScript.Run(ctx, f.rdb, keys, req.Token, strconv.FormatInt(req.UserId, 10), strconv.FormatInt(addressID, 10), req.Qty, string(payload)).Text()
	if err != nil {
		return nil, fmt.Errorf("marketing: 原子秒杀预扣: %w", err)
	}
	if result == "IDEMPOTENCY_KEY_REUSED" {
		return nil, errs.IdempotencyReused
	}
	if result == "FROZEN" || result == "SESSION_CLOSED" {
		return nil, flashUnavailable(v.Status, start, end)
	}
	if result == "QUEUED" {
		return &marketing.FlashReservation{ReservationId: req.Token, Status: "queued"}, nil
	}
	if result != "REPLAY" {
		return nil, errs.Business(result, "秒杀预约未接受")
	}
	return s.GetFlashReservation(ctx, &marketing.FlashReservationReq{ActivitySkuId: req.ActivitySkuId, UserId: req.UserId, ReservationId: req.Token})
}

// boundAddress 取资格签发时绑定的收货地址：资格未消费读资格值“uid:address”；已消费（同一资格重试）读已接受的预约快照，
// 由 Lua 比较完整快照判定是否同一请求。两者都没有说明资格过期或从未签发。
func (f *Flash) boundAddress(ctx context.Context, records, tokenKey string, req *marketing.FlashReserveReq) (int64, error) {
	bound, err := f.rdb.Get(ctx, tokenKey).Result()
	if err == nil {
		uid, address, ok := strings.Cut(bound, ":")
		if !ok || uid != strconv.FormatInt(req.UserId, 10) {
			return 0, errs.Business("INVALID_TOKEN", "秒杀资格不可用")
		}
		return strconv.ParseInt(address, 10, 64)
	}
	if !errors.Is(err, redis.Nil) {
		return 0, fmt.Errorf("marketing: 读取秒杀资格: %w", err)
	}
	raw, err := f.rdb.HGet(ctx, records, req.Token).Result()
	if errors.Is(err, redis.Nil) {
		return 0, errs.Business("INVALID_TOKEN", "秒杀资格不可用")
	}
	if err != nil {
		return 0, fmt.Errorf("marketing: 读取秒杀预约: %w", err)
	}
	var prior flashPayload
	if err := json.Unmarshal([]byte(raw), &prior); err != nil {
		return 0, err
	}
	return prior.AddressID, nil
}

// flashUnavailable 活动不可抢时给买家的原因：未审核、被驳回（场次结束前就已归还）的活动对买家不存在；
// 场次结束后一律为已结束；冻结为暂停；其余按场次时间判断未开始，场次进行中却不可抢也视为暂停。
func flashUnavailable(status string, start, end time.Time) error {
	now := time.Now()
	switch {
	case status == "allocating" || status == "pending" || status == "rejected" || ((status == "returning" || status == "ended") && now.Before(end)):
		return errs.NotFound
	case !now.Before(end):
		return errs.Business("SESSION_ENDED", "本场已经结束")
	case status == "frozen":
		return errs.Business("FROZEN", "活动暂停中")
	case now.Before(start):
		return errs.Business("SESSION_NOT_STARTED", "还没开抢").With("starts_at", start.UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	return errs.Business("FROZEN", "活动暂停中")
}

func (s *Service) GetFlashReservation(ctx context.Context, req *marketing.FlashReservationReq) (*marketing.FlashReservation, error) {
	f, err := s.flashBackend()
	if err != nil {
		return nil, err
	}
	if req.ActivitySkuId <= 0 || req.UserId <= 0 || !validToken(req.ReservationId) {
		return nil, errs.Invalid("预约查询参数不合法")
	}
	v := &marketing.FlashReservation{ReservationId: req.ReservationId}
	var releasePending bool
	err = s.db.QueryRowContext(ctx, `SELECT status,trade_no,reason,release_pending FROM flash_reservation WHERE reservation_id=? AND act_sku_id=? AND user_id=?`, req.ReservationId, req.ActivitySkuId, req.UserId).Scan(&v.Status, &v.TradeNo, &v.Reason, &releasePending)
	if err == nil {
		if releasePending {
			v.Status = "releasing"
		}
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	raw, err := f.rdb.HGet(ctx, f.keys(req.ActivitySkuId)[3], req.ReservationId).Result()
	if errors.Is(err, redis.Nil) {
		return nil, errs.NotFound
	}
	if err != nil {
		return nil, err
	}
	var p flashPayload
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	if p.UserID != req.UserId {
		return nil, errs.NotFound
	}
	v.Status = "queued"
	return v, nil
}

// ReleasePending 在活动行锁内回补，防止与对账快照、结束结算交叉。
func (f *Flash) ReleasePending(ctx context.Context, id int64) error {
	return store.Tx(ctx, f.db, func(tx *sql.Tx) error {
		if _, _, _, err := f.activity(ctx, tx, id, true); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT reservation_id FROM flash_reservation WHERE act_sku_id=? AND release_pending=TRUE ORDER BY reservation_id LIMIT 100`, id)
		if err != nil {
			return err
		}
		var ids []string
		for rows.Next() {
			var rid string
			if err := rows.Scan(&rid); err != nil {
				return errors.Join(err, rows.Close())
			}
			ids = append(ids, rid)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, rid := range ids {
			if _, err := releaseScript.Run(ctx, f.rdb, f.keys(id), rid).Result(); err != nil {
				return fmt.Errorf("marketing: 回补秒杀预约: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `UPDATE flash_reservation SET release_pending=FALSE WHERE reservation_id=?`, rid); err != nil {
				return err
			}
		}
		return nil
	})
}
