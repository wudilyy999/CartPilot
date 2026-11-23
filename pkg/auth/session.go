package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Sessions 在 Redis 中保存登录会话。一个用户的全部键共用 hash tag {<端><uid>}，
// 因此在 Redis Cluster 下也能用单个 Lua 脚本原子地处理“轮换刷新令牌”“淘汰最早会话”“下线其他设备”。
//
//	ix:{b42}        ZSET  sid → 创建毫秒（会话索引）
//	ss:{b42}:<sid>  HASH  device, ip, created_at, active_at, refresh（当前刷新令牌内容指纹）
//	su:{b42}:<sid>  SET   已轮换掉的刷新令牌内容指纹（用于识别重放）
//
// 刷新令牌 = <uid>.<sid>.<随机串>，服务端只存内容指纹。
type Sessions struct {
	rdb    redis.Cmdable
	prefix string
	side   Side
	TTL    time.Duration
	Max    int
	now    func() time.Time
}

func NewSessions(rdb redis.Cmdable, prefix string, side Side) *Sessions {
	return &Sessions{rdb: rdb, prefix: prefix, side: side, TTL: 30 * 24 * time.Hour, Max: 10, now: time.Now}
}

func (s *Sessions) tag(uid int64) string {
	return "{" + string(s.side[0]) + strconv.FormatInt(uid, 10) + "}"
}
func (s *Sessions) index(uid int64) string { return s.prefix + "ix:" + s.tag(uid) }
func (s *Sessions) hash(uid int64, sid string) string {
	return s.prefix + "ss:" + s.tag(uid) + ":" + sid
}
func (s *Sessions) used(uid int64, sid string) string {
	return s.prefix + "su:" + s.tag(uid) + ":" + sid
}

func random(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand 在受支持平台上不会失败
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func digest(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

type Session struct {
	ID      string
	Device  string
	IP      string
	Created time.Time
	Active  time.Time
}

// create：写入会话、加入索引；超过上限时删除最早的会话。ARGV: sid, refresh, device, ip, now_ms, ttl_ms, max, hash前缀, used前缀
var createScript = redis.NewScript(`
local ix = KEYS[1]
redis.call('HSET', KEYS[2], 'device', ARGV[3], 'ip', ARGV[4], 'created_at', ARGV[5], 'active_at', ARGV[5], 'refresh', ARGV[2])
redis.call('PEXPIRE', KEYS[2], ARGV[6])
redis.call('ZADD', ix, ARGV[5], ARGV[1])
redis.call('PEXPIRE', ix, ARGV[6])
local over = redis.call('ZCARD', ix) - tonumber(ARGV[7])
if over > 0 then
  local old = redis.call('ZRANGE', ix, 0, over - 1)
  for _, sid in ipairs(old) do
    redis.call('DEL', ARGV[8] .. sid, ARGV[9] .. sid)
    redis.call('ZREM', ix, sid)
  end
end
return 1
`)

// Create 新建会话，返回会话 ID 与刷新令牌。
func (s *Sessions) Create(ctx context.Context, uid int64, device, ip string) (sid, refresh string, err error) {
	sid = random(12)
	secret := random(32)
	refresh = strconv.FormatInt(uid, 10) + "." + sid + "." + secret
	now := s.now().UnixMilli()
	err = createScript.Run(ctx, s.rdb, []string{s.index(uid), s.hash(uid, sid)},
		sid, digest(secret), device, ip, now, s.TTL.Milliseconds(), s.Max, s.hash(uid, ""), s.used(uid, "")).Err()
	if err != nil {
		return "", "", fmt.Errorf("auth: 创建会话: %w", err)
	}
	return sid, refresh, nil
}

// rotate：返回 1 轮换成功；0 会话不存在；-1 令牌已被轮换过（重放，已吊销该会话）；-2 令牌不属于该会话（不处理）。
// KEYS: index, hash, used；ARGV: sid, presented, next, now_ms, ttl_ms
var rotateScript = redis.NewScript(`
local current = redis.call('HGET', KEYS[2], 'refresh')
if not current then return 0 end
if current == ARGV[2] then
  redis.call('SADD', KEYS[3], ARGV[2])
  redis.call('HSET', KEYS[2], 'refresh', ARGV[3], 'active_at', ARGV[4])
  redis.call('PEXPIRE', KEYS[2], ARGV[5])
  redis.call('PEXPIRE', KEYS[3], ARGV[5])
  redis.call('PEXPIRE', KEYS[1], ARGV[5])
  return 1
end
if redis.call('SISMEMBER', KEYS[3], ARGV[2]) == 1 then
  redis.call('DEL', KEYS[2], KEYS[3])
  redis.call('ZREM', KEYS[1], ARGV[1])
  return -1
end
return -2
`)

var (
	ErrSessionGone   = errors.New("auth: 会话不存在或已过期")
	ErrRefreshReused = errors.New("auth: 刷新令牌被重复使用，会话已吊销")
)

// Rotate 用刷新令牌换新的刷新令牌。旧令牌只能用一次；已轮换掉的令牌再次出现视为泄露，吊销整个会话。
// 格式错误或与会话不符的令牌只返回 ErrSessionGone，不吊销（防止只知道会话 ID 的人恶意下线他人）。
func (s *Sessions) Rotate(ctx context.Context, refresh string) (uid int64, sid, next string, err error) {
	parts := strings.Split(refresh, ".")
	if len(parts) != 3 {
		return 0, "", "", ErrSessionGone
	}
	uid, perr := strconv.ParseInt(parts[0], 10, 64)
	if perr != nil || uid <= 0 || parts[1] == "" || parts[2] == "" {
		return 0, "", "", ErrSessionGone
	}
	sid = parts[1]
	secret := random(32)
	n, err := rotateScript.Run(ctx, s.rdb, []string{s.index(uid), s.hash(uid, sid), s.used(uid, sid)},
		sid, digest(parts[2]), digest(secret), s.now().UnixMilli(), s.TTL.Milliseconds()).Int()
	if err != nil {
		return 0, "", "", fmt.Errorf("auth: 轮换刷新令牌: %w", err)
	}
	switch n {
	case 1:
		return uid, sid, parts[0] + "." + sid + "." + secret, nil
	case -1:
		return 0, "", "", ErrRefreshReused
	default:
		return 0, "", "", ErrSessionGone
	}
}

// Alive 确认会话仍存在，网关每次鉴权调用。
func (s *Sessions) Alive(ctx context.Context, uid int64, sid string) (bool, error) {
	n, err := s.rdb.Exists(ctx, s.hash(uid, sid)).Result()
	if err != nil {
		return false, fmt.Errorf("auth: 查询会话: %w", err)
	}
	return n == 1, nil
}

func (s *Sessions) List(ctx context.Context, uid int64) ([]Session, error) {
	sids, err := s.rdb.ZRevRange(ctx, s.index(uid), 0, -1).Result()
	if err != nil {
		return nil, fmt.Errorf("auth: 列出会话: %w", err)
	}
	out := make([]Session, 0, len(sids))
	for _, sid := range sids {
		fields, err := s.rdb.HGetAll(ctx, s.hash(uid, sid)).Result()
		if err != nil {
			return nil, fmt.Errorf("auth: 读取会话: %w", err)
		}
		if len(fields) == 0 {
			continue // 索引里残留的已过期会话
		}
		for _, field := range []string{"device", "ip", "created_at", "active_at"} {
			if _, ok := fields[field]; !ok {
				return nil, fmt.Errorf("auth: 会话 %s 缺少字段 %s", sid, field)
			}
		}
		created, err := strconv.ParseInt(fields["created_at"], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("auth: 会话 %s 的 created_at 无效: %w", sid, err)
		}
		active, err := strconv.ParseInt(fields["active_at"], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("auth: 会话 %s 的 active_at 无效: %w", sid, err)
		}
		out = append(out, Session{ID: sid, Device: fields["device"], IP: fields["ip"], Created: time.UnixMilli(created).UTC(), Active: time.UnixMilli(active).UTC()})
	}
	return out, nil
}

// revoke：删除指定会话；ARGV[1]="*" 时删除全部，ARGV[2] 为需要保留的会话。
var revokeScript = redis.NewScript(`
local removed = 0
local targets
if ARGV[1] == '*' then targets = redis.call('ZRANGE', KEYS[1], 0, -1) else targets = {ARGV[1]} end
for _, sid in ipairs(targets) do
  if sid ~= ARGV[2] then
    removed = removed + redis.call('DEL', ARGV[3] .. sid)
    redis.call('DEL', ARGV[4] .. sid)
    redis.call('ZREM', KEYS[1], sid)
  end
end
return removed
`)

// Revoke 下线一个会话，返回是否确实存在。
func (s *Sessions) Revoke(ctx context.Context, uid int64, sid string) (bool, error) {
	n, err := revokeScript.Run(ctx, s.rdb, []string{s.index(uid)}, sid, "", s.hash(uid, ""), s.used(uid, "")).Int()
	if err != nil {
		return false, fmt.Errorf("auth: 下线会话: %w", err)
	}
	return n == 1, nil
}

// RevokeAll 下线该用户全部会话，keep 非空时保留该会话（改密码时保留当前设备）。
func (s *Sessions) RevokeAll(ctx context.Context, uid int64, keep string) error {
	if err := revokeScript.Run(ctx, s.rdb, []string{s.index(uid)}, "*", keep, s.hash(uid, ""), s.used(uid, "")).Err(); err != nil {
		return fmt.Errorf("auth: 下线全部会话: %w", err)
	}
	return nil
}
