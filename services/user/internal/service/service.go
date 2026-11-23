// Package service 实现 user 服务的业务逻辑（docs/platform/04 §1）。业务错误统一为 *errs.Error，由 pkg/rpc 传给网关。
package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/redis/go-redis/v9"

	user "github.com/Zesadv7/voyacart-agent/api/gen/user"
	"github.com/Zesadv7/voyacart-agent/pkg/auth"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/outbox"
	"github.com/Zesadv7/voyacart-agent/pkg/password"
	"github.com/Zesadv7/voyacart-agent/pkg/pii"
	"github.com/Zesadv7/voyacart-agent/pkg/ratelimit"
	"github.com/Zesadv7/voyacart-agent/pkg/store"
)

var phonePattern = regexp.MustCompile(`^1\d{10}$`)

// Config 是服务的运行参数；时限与阈值与 docs/platform/04 §1 一致。
type Config struct {
	AccessTTL    time.Duration
	RefreshTTL   time.Duration
	SMSCodeTTL   time.Duration
	LockTTL      time.Duration
	DevCode      bool
	MaxSessions  int
	MaxAddresses int
}

// Service 持有账号服务依赖。Redis 键均加 prefix，测试可共享同一容器。
type Service struct {
	db       *sql.DB
	rdb      redis.Cmdable
	prefix   string
	ids      *idgen.Generator
	tokens   *auth.Signer
	sessions *auth.Sessions
	box      *pii.Box
	events   *outbox.Writer
	limits   *ratelimit.Limiter
	cfg      Config
}

func New(db *sql.DB, rdb redis.Cmdable, prefix string, ids *idgen.Generator, tokens *auth.Signer, box *pii.Box, cfg Config) *Service {
	sessions := auth.NewSessions(rdb, prefix, auth.Buyer)
	sessions.TTL = cfg.RefreshTTL
	sessions.Max = cfg.MaxSessions
	return &Service{
		db: db, rdb: rdb, prefix: prefix, ids: ids, tokens: tokens, box: box,
		sessions: sessions, events: outbox.NewWriter(ids, "user"), limits: ratelimit.New(rdb, prefix), cfg: cfg,
	}
}

func (s *Service) key(parts ...string) string { return s.prefix + strings.Join(parts, "") }

func checkPhone(phone string) *errs.Error {
	if !phonePattern.MatchString(phone) {
		return errs.InvalidField("phone", "请输入正确的手机号")
	}
	return nil
}

func checkPassword(value string) *errs.Error {
	if len(value) < 8 || len(value) > 32 || !regexp.MustCompile(`[A-Za-z]`).MatchString(value) || !regexp.MustCompile(`\d`).MatchString(value) {
		return errs.InvalidField("password", "密码需为 8–32 位，同时包含字母和数字")
	}
	return nil
}

func (s *Service) now() int64 { return time.Now().UTC().UnixMilli() }

// account 是数据库中的一个用户；phone 为解密后的明文，仅内存中使用。
type account struct {
	id           int64
	phone        string
	passwordHash string
	nickname     string
	created      int64
	status       string
}

func (s *Service) findByPhone(ctx context.Context, phone string) (*account, error) {
	var a account
	var cipher []byte
	var created time.Time
	err := s.db.QueryRowContext(ctx, `SELECT id, phone_cipher, password_hash, nickname, status, created_at FROM user WHERE phone_digest=?`, s.box.Digest(phone)).
		Scan(&a.id, &cipher, &a.passwordHash, &a.nickname, &a.status, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("user: 查询手机号: %w", err)
	}
	plain, err := s.box.Open(cipher, "user.phone")
	if err != nil {
		return nil, fmt.Errorf("user: 解密手机号: %w", err)
	}
	a.phone = plain
	a.created = created.UnixMilli()
	return &a, nil
}

func (s *Service) profile(a *account) *user.Profile {
	return &user.Profile{Id: a.id, Nickname: a.nickname, PhoneMasked: pii.MaskPhone(a.phone), MemberSinceMs: a.created}
}

// SendSmsCode：IP 与手机号限流、同一手机号失败过多后人机验证，验证码只存内容指纹。
func (s *Service) SendSmsCode(ctx context.Context, req *user.SendSmsCodeReq) (*user.SendSmsCodeResp, error) {
	if e := checkPhone(req.GetPhone()); e != nil {
		return nil, e
	}
	scene := req.GetScene()
	if scene != "login" && scene != "register" && scene != "reset" && scene != "bind" {
		return nil, errs.InvalidField("scene", "scene 不合法")
	}
	phone := req.GetPhone()
	ipDecision, err := s.limits.SlidingWindow(ctx, s.key("sms:ip:", req.GetIp()), time.Hour, 10)
	if err != nil {
		return nil, fmt.Errorf("user: IP 限流: %w", err)
	}
	if !ipDecision.Allowed {
		return nil, errs.RateLimited
	}
	phoneDecision, err := s.limits.SlidingWindow(ctx, s.key("sms:phone:", phone), 24*time.Hour, 10)
	if err != nil {
		return nil, fmt.Errorf("user: 手机号限流: %w", err)
	}
	if !phoneDecision.Allowed {
		return nil, errs.RateLimited
	}
	a, err := s.findByPhone(ctx, phone)
	if err != nil {
		return nil, err
	}
	if a != nil {
		failures, err := s.rdb.Get(ctx, s.key("login:fail:", strconv.FormatInt(a.id, 10))).Int()
		if err != nil && !errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("user: 查询登录失败次数: %w", err)
		}
		if failures >= 3 && !req.GetCaptchaPassed() {
			return nil, errs.Business("CAPTCHA_REQUIRED", "请先完成安全验证")
		}
	}
	code, err := sixDigits()
	if err != nil {
		return nil, err
	}
	ttl := s.cfg.SMSCodeTTL
	wait, err := sendScript.Run(ctx, s.rdb, []string{s.key("sms:last:", scene, ":", phone), s.key("sms:", scene, ":", phone)},
		int64(time.Minute/time.Millisecond), hexDigest(s.box.Digest(code)), int64(ttl/time.Millisecond)).Int64()
	if err != nil {
		return nil, fmt.Errorf("user: 保存验证码: %w", err)
	}
	if wait > 0 {
		return nil, (&errs.Error{Status: 429, Code: "SMS_TOO_FREQUENT", Message: "验证码发送太频繁，请稍后再试", Retryable: true}).With("retry_after", int((time.Duration(wait)*time.Millisecond+time.Second-1)/time.Second))
	}
	resp := &user.SendSmsCodeResp{ExpiresIn: int32(ttl.Seconds()), ResendAfter: 60}
	if s.cfg.DevCode {
		resp.DevCode = &code
	}
	return resp, nil
}

func sixDigits() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return "", fmt.Errorf("user: 生成验证码: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()+100000), nil
}

// sendScript：60 秒闸门与验证码写入必须原子，否则并发请求会互相覆盖验证码。
var sendScript = redis.NewScript(`
local ok = redis.call('SET', KEYS[1], '1', 'NX', 'PX', ARGV[1])
if not ok then return redis.call('PTTL', KEYS[1]) end
redis.call('SET', KEYS[2], ARGV[2], 'PX', ARGV[3])
return 0
`)

// consumeSmsCode 原子比较内容指纹并删除；每次错误减少一次机会，用尽即删除。
var consumeScript = redis.NewScript(`
local digest = redis.call('GET', KEYS[1])
if not digest then return 0 end
if digest == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
local left = redis.call('DECR', KEYS[2])
if left <= 0 then
  redis.call('DEL', KEYS[1])
  redis.call('DEL', KEYS[2])
end
return -1
`)

func (s *Service) consumeSmsCode(ctx context.Context, phone, scene, code string) error {
	key := s.key("sms:", scene, ":", phone)
	ok, err := consumeScript.Run(ctx, s.rdb, []string{key, key + ":attempts"}, hexDigest(s.box.Digest(code)), 5).Int()
	if err != nil {
		return fmt.Errorf("user: 校验验证码: %w", err)
	}
	if ok == 0 {
		return errs.Business("SMS_CODE_INVALID", "验证码已过期，请重新获取")
	}
	if ok < 0 {
		return errs.Business("SMS_CODE_INVALID", "验证码不正确")
	}
	return nil
}

func hexDigest(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2], out[i*2+1] = digits[v>>4], digits[v&15]
	}
	return string(out)
}

// checkLoginLock 返回是否处于锁定，以及失败次数（用于要求人机验证）。
func (s *Service) checkLoginLock(ctx context.Context, id int64) (locked bool, failures int, err error) {
	key := s.key("login:lock:", strconv.FormatInt(id, 10))
	ttl, err := s.rdb.PTTL(ctx, key).Result()
	if err != nil {
		return false, 0, fmt.Errorf("user: 查询账号锁: %w", err)
	}
	if ttl > 0 {
		return true, 0, nil
	}
	failures, err = s.rdb.Get(ctx, s.key("login:fail:", strconv.FormatInt(id, 10))).Int()
	if err != nil && !errors.Is(err, redis.Nil) {
		return false, 0, fmt.Errorf("user: 查询失败次数: %w", err)
	}
	return false, failures, nil
}

func (s *Service) wrongPassword(ctx context.Context, id int64) error {
	key := s.key("login:fail:", strconv.FormatInt(id, 10))
	n, err := s.rdb.Incr(ctx, key).Result()
	if err != nil {
		return fmt.Errorf("user: 记录密码错误: %w", err)
	}
	if n == 1 {
		if err := s.rdb.Expire(ctx, key, s.cfg.LockTTL).Err(); err != nil {
			return fmt.Errorf("user: 设置失败次数期限: %w", err)
		}
	}
	if n >= 5 {
		if err := s.rdb.Set(ctx, s.key("login:lock:", strconv.FormatInt(id, 10)), 1, s.cfg.LockTTL).Err(); err != nil {
			return fmt.Errorf("user: 锁定账号: %w", err)
		}
		if err := s.rdb.Del(ctx, key).Err(); err != nil {
			return fmt.Errorf("user: 清零失败次数: %w", err)
		}
		return errs.Business("ACCOUNT_LOCKED", "密码错误次数过多，请 15 分钟后再试或使用验证码登录")
	}
	return errs.Business("CREDENTIALS_INVALID", "手机号或密码不正确").With("captcha_required", n >= 3)
}

// createUser 用手机号唯一索引保证并发短信注册只创建一个账号。
func (s *Service) createUser(ctx context.Context, phone, pwd string) (*account, error) {
	id, err := s.ids.Next()
	if err != nil {
		return nil, err
	}
	hash := ""
	if pwd != "" {
		hash = password.Hash(pwd, password.Default)
	}
	a := &account{id: id, phone: phone, passwordHash: hash, nickname: "用户" + phone[len(phone)-4:], created: s.now(), status: "active"}
	now := time.UnixMilli(a.created).UTC()
	_, err = s.db.ExecContext(ctx, `INSERT INTO user (id, phone_cipher, phone_digest, password_hash, nickname, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?)`, id, s.box.Seal(phone, "user.phone"), s.box.Digest(phone), hash, a.nickname, now, now)
	if store.IsDuplicate(err) {
		existing, lookupErr := s.findByPhone(ctx, phone)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing != nil {
			return existing, nil
		}
	}
	if err != nil {
		return nil, fmt.Errorf("user: 创建账号: %w", err)
	}
	return a, nil
}

func (s *Service) tokenPair(ctx context.Context, a *account, device, ip string) (*user.TokenPair, error) {
	sid, refresh, err := s.sessions.Create(ctx, a.id, device, ip)
	if err != nil {
		return nil, err
	}
	access, err := s.tokens.Sign(auth.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(a.id, 10)}, Side: auth.Buyer, SID: sid}, s.cfg.AccessTTL)
	if err != nil {
		return nil, fmt.Errorf("user: 签发访问令牌: %w", err)
	}
	return &user.TokenPair{AccessToken: access, RefreshToken: refresh, ExpiresIn: int32(s.cfg.AccessTTL.Seconds())}, nil
}

func (s *Service) logLogin(ctx context.Context, a *account, ip, device, result string) error {
	return store.Tx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := s.events.Add(ctx, tx, outbox.Event{Topic: "vc_notify", Tag: "login", Type: "user.login", Data: map[string]any{
			"user_id": strconv.FormatInt(a.id, 10), "ip": ip, "device": device, "result": result,
		}})
		return err
	})
}

// Login：验证码登录不存在时自动注册；密码登录有锁定与人机验证规则。
func (s *Service) Login(ctx context.Context, req *user.LoginReq) (*user.LoginResp, error) {
	phone := req.GetPhone()
	if e := checkPhone(phone); e != nil {
		return nil, e
	}
	a, err := s.findByPhone(ctx, phone)
	if err != nil {
		return nil, err
	}
	sms := req.GetSmsCode()
	pwd := req.GetPassword()
	if sms == "" && pwd == "" {
		return nil, errs.Invalid("请输入验证码或密码")
	}
	scene := "login"
	if req.GetRegister() && a == nil {
		scene = "register"
		if e := checkPassword(pwd); e != nil {
			return nil, e
		}
	}
	if a != nil {
		locked, failures, err := s.checkLoginLock(ctx, a.id)
		if err != nil {
			return nil, err
		}
		if locked {
			return nil, errs.Business("ACCOUNT_LOCKED", "密码错误次数过多，请 15 分钟后再试或使用验证码登录")
		}
		if pwd != "" && failures >= 3 && !req.GetCaptchaPassed() {
			return nil, errs.Business("CAPTCHA_REQUIRED", "请先完成安全验证")
		}
	}
	result := "sms"
	if sms != "" {
		if err := s.consumeSmsCode(ctx, phone, scene, sms); err != nil {
			return nil, err
		}
		if a == nil {
			a, err = s.createUser(ctx, phone, pwd)
			if err != nil {
				return nil, err
			}
		}
	} else {
		result = "password"
		if a == nil {
			return nil, errs.Business("CREDENTIALS_INVALID", "手机号或密码不正确")
		}
		ok, err := password.Verify(pwd, a.passwordHash)
		if err != nil {
			return nil, fmt.Errorf("user: 校验密码: %w", err)
		}
		if !ok {
			return nil, s.wrongPassword(ctx, a.id)
		}
		s.rdb.Del(ctx, s.key("login:fail:", strconv.FormatInt(a.id, 10)))
	}
	if a.status != "active" {
		return nil, errs.Business("ACCOUNT_DISABLED", "账号已停用")
	}
	if err := s.logLogin(ctx, a, req.GetIp(), req.GetDevice(), result); err != nil {
		return nil, err
	}
	pair, err := s.tokenPair(ctx, a, req.GetDevice(), req.GetIp())
	if err != nil {
		return nil, err
	}
	return &user.LoginResp{Tokens: pair, Profile: s.profile(a)}, nil
}

func (s *Service) Refresh(ctx context.Context, req *user.RefreshReq) (*user.TokenPair, error) {
	uid, sid, next, err := s.sessions.Rotate(ctx, req.GetRefreshToken())
	if err != nil {
		if errors.Is(err, auth.ErrSessionGone) || errors.Is(err, auth.ErrRefreshReused) {
			return nil, errs.Unauthenticated
		}
		return nil, fmt.Errorf("user: 轮换刷新令牌: %w", err)
	}
	var a account
	var cipher []byte
	var created time.Time
	var status string
	if err := s.db.QueryRowContext(ctx, `SELECT id, phone_cipher, nickname, created_at, status FROM user WHERE id=?`, uid).
		Scan(&a.id, &cipher, &a.nickname, &created, &status); errors.Is(err, sql.ErrNoRows) {
		return nil, errs.Unauthenticated
	} else if err != nil {
		return nil, fmt.Errorf("user: 查询用户: %w", err)
	}
	if status != "active" {
		return nil, errs.Business("ACCOUNT_DISABLED", "账号已停用")
	}
	plain, err := s.box.Open(cipher, "user.phone")
	if err != nil {
		return nil, fmt.Errorf("user: 解密手机号: %w", err)
	}
	a.phone, a.created = plain, created.UnixMilli()
	access, err := s.tokens.Sign(auth.Claims{RegisteredClaims: jwt.RegisteredClaims{Subject: strconv.FormatInt(uid, 10)}, Side: auth.Buyer, SID: sid}, s.cfg.AccessTTL)
	if err != nil {
		return nil, fmt.Errorf("user: 签发访问令牌: %w", err)
	}
	return &user.TokenPair{AccessToken: access, RefreshToken: next, ExpiresIn: int32(s.cfg.AccessTTL.Seconds())}, nil
}

func (s *Service) Logout(ctx context.Context, req *user.SessionRef) (*user.Empty, error) {
	if _, err := s.sessions.Revoke(ctx, req.GetUserId(), req.GetSid()); err != nil {
		return nil, err
	}
	return &user.Empty{}, nil
}

func (s *Service) ResetPassword(ctx context.Context, req *user.ResetPasswordReq) (*user.Empty, error) {
	phone := req.GetPhone()
	if e := checkPhone(phone); e != nil {
		return nil, e
	}
	if e := checkPassword(req.GetNewPassword_()); e != nil {
		return nil, e
	}
	a, err := s.findByPhone(ctx, phone)
	if err != nil {
		return nil, err
	}
	if a == nil {
		return nil, errs.Business("ACCOUNT_NOT_FOUND", "这个手机号还没有注册")
	}
	if err := s.consumeSmsCode(ctx, phone, "reset", req.GetSmsCode()); err != nil {
		return nil, err
	}
	hash := password.Hash(req.GetNewPassword_(), password.Default)
	if _, err := s.db.ExecContext(ctx, `UPDATE user SET password_hash=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, hash, a.id); err != nil {
		return nil, fmt.Errorf("user: 重置密码: %w", err)
	}
	// 走短信重置说明旧密码可能已泄露：下线全部会话（含刷新令牌），并清除失败计数与锁定，让新密码立即可用。
	if err := s.sessions.RevokeAll(ctx, a.id, ""); err != nil {
		return nil, fmt.Errorf("user: 重置密码后下线会话: %w", err)
	}
	uid := strconv.FormatInt(a.id, 10)
	// 两个键分开删除，Redis 集群下不跨槽。
	for _, k := range []string{s.key("login:fail:", uid), s.key("login:lock:", uid)} {
		if err := s.rdb.Del(ctx, k).Err(); err != nil {
			return nil, fmt.Errorf("user: 重置密码后清除登录锁: %w", err)
		}
	}
	return &user.Empty{}, nil
}

func (s *Service) ChangePassword(ctx context.Context, req *user.ChangePasswordReq) (*user.Empty, error) {
	ref := req.GetSession()
	if e := checkPassword(req.GetNewPassword_()); e != nil {
		return nil, e
	}
	var hash string
	if err := s.db.QueryRowContext(ctx, `SELECT password_hash FROM user WHERE id=?`, ref.GetUserId()).Scan(&hash); err != nil {
		return nil, fmt.Errorf("user: 查询密码: %w", err)
	}
	ok, err := password.Verify(req.GetOldPassword(), hash)
	if err != nil {
		return nil, fmt.Errorf("user: 校验原密码: %w", err)
	}
	if !ok {
		return nil, errs.Business("CREDENTIALS_INVALID", "原密码不正确").With("fields", map[string]string{"old_password": "不正确"})
	}
	next := password.Hash(req.GetNewPassword_(), password.Default)
	if _, err := s.db.ExecContext(ctx, `UPDATE user SET password_hash=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`, next, ref.GetUserId()); err != nil {
		return nil, fmt.Errorf("user: 修改密码: %w", err)
	}
	if err := s.sessions.RevokeAll(ctx, ref.GetUserId(), ref.GetSid()); err != nil {
		return nil, err
	}
	return &user.Empty{}, nil
}

func (s *Service) ChangePhone(ctx context.Context, req *user.ChangePhoneReq) (*user.Profile, error) {
	phone := req.GetPhone()
	if e := checkPhone(phone); e != nil {
		return nil, e
	}
	existing, err := s.findByPhone(ctx, phone)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.id != req.GetUserId() {
		return nil, errs.Conflict("PHONE_TAKEN")
	}
	if err := s.consumeSmsCode(ctx, phone, "bind", req.GetSmsCode()); err != nil {
		return nil, err
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE user SET phone_cipher=?, phone_digest=?, updated_at=UTC_TIMESTAMP(3) WHERE id=?`,
		s.box.Seal(phone, "user.phone"), s.box.Digest(phone), req.GetUserId()); err != nil {
		if store.IsDuplicate(err) {
			return nil, errs.Conflict("PHONE_TAKEN")
		}
		return nil, fmt.Errorf("user: 修改手机号: %w", err)
	}
	return s.GetProfile(ctx, &user.UserRef{UserId: req.GetUserId()})
}

func (s *Service) getUser(ctx context.Context, id int64) (*account, error) {
	var a account
	var cipher []byte
	var created time.Time
	if err := s.db.QueryRowContext(ctx, `SELECT id, phone_cipher, nickname, created_at FROM user WHERE id=?`, id).
		Scan(&a.id, &cipher, &a.nickname, &created); err != nil {
		return nil, fmt.Errorf("user: 查询用户 %d: %w", id, err)
	}
	plain, err := s.box.Open(cipher, "user.phone")
	if err != nil {
		return nil, fmt.Errorf("user: 解密手机号: %w", err)
	}
	a.phone, a.created = plain, created.UnixMilli()
	return &a, nil
}

func (s *Service) GetProfile(ctx context.Context, req *user.UserRef) (*user.Profile, error) {
	a, err := s.getUser(ctx, req.GetUserId())
	if err != nil {
		return nil, err
	}
	return s.profile(a), nil
}

func (s *Service) ListSessions(ctx context.Context, req *user.UserRef) (*user.ListSessionsResp, error) {
	items, err := s.sessions.List(ctx, req.GetUserId())
	if err != nil {
		return nil, err
	}
	out := make([]*user.SessionInfo, 0, len(items))
	for _, it := range items {
		out = append(out, &user.SessionInfo{Sid: it.ID, Device: it.Device, Ip: it.IP, CreatedMs: it.Created.UnixMilli(), ActiveMs: it.Active.UnixMilli()})
	}
	return &user.ListSessionsResp{Items: out}, nil
}

func (s *Service) RevokeSession(ctx context.Context, req *user.SessionRef) (*user.Empty, error) {
	ok, err := s.sessions.Revoke(ctx, req.GetUserId(), req.GetSid())
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errs.NotFound
	}
	return &user.Empty{}, nil
}

// LookupBuyerByPhone 不读取手机号原文或密码；进程的运营订单中间件负责验权。
func (s *Service) LookupBuyerByPhone(ctx context.Context, req *user.OpsBuyerPhoneReq) (*user.OpsBuyerRef, error) {
	if err := checkPhone(req.GetPhone()); err != nil {
		return nil, err
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM user WHERE phone_digest=?`, s.box.Digest(req.GetPhone())).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return &user.OpsBuyerRef{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("user: 运营查询手机号: %w", err)
	}
	return &user.OpsBuyerRef{Id: &id}, nil
}
