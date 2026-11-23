package service

import (
	"context"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	marketing "github.com/Zesadv7/voyacart-agent/api/gen/marketing"
	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

// Profiles 读取账号注册时间（user 服务）。
type Profiles interface {
	GetProfile(ctx context.Context, req *user.UserRef) (*user.Profile, error)
}

// 秒杀防刷阈值（docs/platform/08 §4.6）：同一设备 / 同一 IP 一小时内最多替这么多个账号取资格。
const (
	flashMinAccountAge = 24 * time.Hour
	flashDeviceUsers   = 3
	flashIPUsers       = 10
	flashRiskWindow    = time.Hour
)

var (
	errFlashBlocked    = errs.New(403, "FLASH_RISK_BLOCKED", "账号存在风险，暂时不能参加秒杀")
	errFlashNewAccount = errs.New(403, "FLASH_ACCOUNT_TOO_NEW", "新注册的账号 24 小时后才能参加秒杀")
	errFlashCrowded    = errs.New(403, "FLASH_DEVICE_CROWDED", "这台设备或网络登录的账号太多，暂时不能参加秒杀")
)

// FlashRisk 是取资格前的风控：黑名单（运营写入 risk:block:{user|device|ip}）、新账号、同设备 / 同 IP 账号数。
// 地址归属已由网关按本人地址簿校验，令牌也与用户、地址绑定。
type FlashRisk struct {
	rdb      redis.Cmdable
	prefix   string
	profiles Profiles
	now      func() time.Time
}

func NewFlashRisk(rdb redis.Cmdable, prefix string, profiles Profiles) *FlashRisk {
	return &FlashRisk{rdb: rdb, prefix: prefix, profiles: profiles, now: time.Now}
}

// riskScript 原子登记账号并判断窗口内的账号数：已登记的账号重复取资格不占名额；超限时不登记。
// KEYS: 账号集合  ARGV: uid, 上限, 窗口毫秒
var riskScript = redis.NewScript(`if redis.call('SISMEMBER', KEYS[1], ARGV[1]) == 1 then return 1 end
if redis.call('HGET',KEYS[2],'enabled')=='0' then return 1 end
local limit=tonumber(redis.call('HGET',KEYS[2],'threshold') or ARGV[2])
if redis.call('SCARD', KEYS[1]) >= limit then return 0 end
redis.call('SADD', KEYS[1], ARGV[1])
if redis.call('PTTL', KEYS[1]) < 0 then redis.call('PEXPIRE', KEYS[1], ARGV[3]) end
return 1`)

func (r *FlashRisk) Check(ctx context.Context, req *marketing.FlashTokenReq) error {
	uid := strconv.FormatInt(req.GetUserId(), 10)
	for kind, value := range map[string]string{"user": uid, "device": req.GetDeviceId(), "ip": req.GetIp()} {
		key := r.prefix + "risk:block:" + kind
		blocked, err := riskMember.Run(ctx, r.rdb, []string{key, key + ":meta"}, value, r.now().UnixMilli()).Int()
		if err != nil {
			return err
		}
		if blocked == 1 {
			return errFlashBlocked
		}
	}
	profile, err := r.profiles.GetProfile(ctx, &user.UserRef{UserId: req.GetUserId()})
	if err != nil {
		return err
	}
	if r.now().Sub(time.UnixMilli(profile.GetMemberSinceMs())) < flashMinAccountAge {
		return errFlashNewAccount
	}
	for _, rule := range []struct {
		kind, value string
		limit       int
	}{
		{"device", req.GetDeviceId(), flashDeviceUsers},
		{"ip", req.GetIp(), flashIPUsers},
	} {
		ok, err := riskScript.Run(ctx, r.rdb, []string{r.prefix + "risk:fs:" + rule.kind + ":" + rule.value, r.prefix + "risk:rule:" + rule.kind}, uid, rule.limit, flashRiskWindow.Milliseconds()).Int()
		if err != nil {
			return err
		}
		if ok == 0 {
			events := r.prefix + "risk:events"
			if err := riskHit.Run(ctx, r.rdb, []string{events, events + ":state"}, rule.kind, rule.value).Err(); err != nil {
				return err
			}
			return errFlashCrowded
		}
	}
	return nil
}
