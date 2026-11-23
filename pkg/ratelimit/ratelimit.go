// Package ratelimit 提供集群级限流（docs/platform/03 §8）：
// 用户维度用 Redis 令牌桶，未登录接口的 IP 维度用滑动窗口。时间取 Redis 服务端 TIME，避免各实例时钟不一致。
package ratelimit

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type Decision struct {
	Allowed    bool
	Remaining  int64
	RetryAfter time.Duration
}

// tokenBucket: KEYS[1]=桶；ARGV: rate(每秒), burst, cost。返回 {allowed, remaining, retry_after_ms}。
var tokenBucket = redis.NewScript(`
local rate = tonumber(ARGV[1])
local burst = tonumber(ARGV[2])
local cost = tonumber(ARGV[3])
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local b = redis.call('HMGET', KEYS[1], 'tokens', 'ts')
local tokens = tonumber(b[1]) or burst
local ts = tonumber(b[2]) or now
tokens = math.min(burst, tokens + (now - ts) * rate / 1000)
local allowed = 0
local retry = 0
if tokens >= cost then
  tokens = tokens - cost
  allowed = 1
else
  retry = math.ceil((cost - tokens) * 1000 / rate)
end
redis.call('HSET', KEYS[1], 'tokens', tokens, 'ts', now)
redis.call('PEXPIRE', KEYS[1], math.ceil(burst * 1000 / rate) + 1000)
return {allowed, math.floor(tokens), retry}
`)

// slidingWindow: KEYS[1]=ZSET；ARGV: window_ms, limit, member。返回 {allowed, remaining, retry_after_ms}。
var slidingWindow = redis.NewScript(`
local window = tonumber(ARGV[1])
local limit = tonumber(ARGV[2])
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
local n = redis.call('ZCARD', KEYS[1])
if n >= limit then
  local oldest = redis.call('ZRANGE', KEYS[1], 0, 0, 'WITHSCORES')
  return {0, 0, tonumber(oldest[2]) + window - now}
end
redis.call('ZADD', KEYS[1], now, ARGV[3])
redis.call('PEXPIRE', KEYS[1], window)
return {1, limit - n - 1, 0}
`)

type Limiter struct {
	rdb    redis.Cmdable
	prefix string
}

func New(rdb redis.Cmdable, prefix string) *Limiter { return &Limiter{rdb: rdb, prefix: prefix} }

// TokenBucket 以 rate/秒补充、容量 burst；subject 一般为 “接口组:用户ID”。
func (l *Limiter) TokenBucket(ctx context.Context, subject string, rate float64, burst int) (Decision, error) {
	return l.run(ctx, tokenBucket, l.prefix+"rl:tb:"+subject, rate, burst, 1)
}

// SlidingWindow 限制 window 内最多 limit 次。窗口成员由服务端随机生成，客户端无法通过重复请求号绕过。
func (l *Limiter) SlidingWindow(ctx context.Context, subject string, window time.Duration, limit int) (Decision, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand 在受支持平台上不会失败
	}
	return l.run(ctx, slidingWindow, l.prefix+"rl:sw:"+subject, window.Milliseconds(), limit, hex.EncodeToString(b))
}

func (l *Limiter) run(ctx context.Context, s *redis.Script, key string, args ...any) (Decision, error) {
	res, err := s.Run(ctx, l.rdb, []string{key}, args...).Int64Slice()
	if err != nil {
		return Decision{}, fmt.Errorf("ratelimit: %s: %w", key, err)
	}
	return Decision{Allowed: res[0] == 1, Remaining: res[1], RetryAfter: time.Duration(res[2]) * time.Millisecond}, nil
}

// BuyerPublicRules 对应买家网关三个按 IP 计算的一小时滑窗。
var BuyerPublicRules = []struct {
	Key, Label string
	Default    int
}{
	{"sms", "发送验证码", 10}, {"login", "买家登录", 20}, {"reset", "重置密码", 10},
}

func (l *Limiter) BuyerPublicWindow(ctx context.Context, group, ip string, window time.Duration, limit int) (Decision, error) {
	value, err := l.rdb.HGet(ctx, l.prefix+"ops:limit:"+group, "limit").Int()
	if err != nil && err != redis.Nil {
		return Decision{}, err
	}
	if err == nil {
		limit = value
	}
	return l.SlidingWindow(ctx, group+":"+ip, window, limit)
}
