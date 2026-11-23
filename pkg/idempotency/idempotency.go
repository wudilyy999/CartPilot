// Package idempotency 是网关层幂等（docs/platform/03 §5 第一层）：拦截双击与网络重试。
// 资金与库存操作在领域服务内另有唯一索引作为第二层，Redis 记录丢失也不会重复执行。
//
// 记录值：处理中 "P:<指纹>:<占用令牌>"；已完成 "D:<指纹>\n<状态码>\n<响应体>"；
// 已提交 "C:<指纹>\n<占用令牌>\n<数据>"：写入已提交、响应还没生成（如购物车写入后读视图失败），同键重试只重新生成响应。
// 占用令牌由 Begin 返回，Complete / Commit / Abandon 只在记录仍属于本次占用时生效：
// 处理中记录过期后被同指纹的重试重新占用，晚到的旧请求也不会改写或删除新记录。
// 处理中记录只保留 InFlightTTL（默认 2 分钟，长于网关请求超时），已提交与已完成保留 DoneTTL（24 小时）。
package idempotency

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

type Store struct {
	rdb         redis.Cmdable
	prefix      string
	InFlightTTL time.Duration
	DoneTTL     time.Duration
}

func New(rdb redis.Cmdable, prefix string) *Store {
	return &Store{rdb: rdb, prefix: prefix, InFlightTTL: 2 * time.Minute, DoneTTL: 24 * time.Hour}
}

// Fingerprint = 方法 + 路由模板 + 规范化请求体的内容指纹。主体 ID 已体现在键里。
// JSON 请求体先规范化（对象键排序、去除空白），字段顺序或格式不同的同一请求得到相同指纹；
// 非 JSON 请求体按原始字节计算。
func Fingerprint(method, route string, body []byte) string {
	h := sha256.New()
	h.Write([]byte(method + " " + route + "\n"))
	h.Write(canonical(body))
	return hex.EncodeToString(h.Sum(nil))
}

func canonical(body []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil || dec.More() {
		return body
	}
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

// Response 是 Begin 发现同一请求已有结果时返回的内容。
// Committed 为 false：已完成，Status 与 Body 是保存的响应，原样返回。
// Committed 为 true：写入已提交、响应还没生成，Body 是 Commit 保存的数据。调用方不能再执行写入，
// 只用 Body 重新生成响应，再以 Begin 返回的令牌 Complete（生成成功）或 Commit（仍然失败）。
type Response struct {
	Status    int
	Body      []byte
	Committed bool
}

var (
	ErrInFlight = errors.New("idempotency: 同一请求仍在处理")
	ErrReused   = errors.New("idempotency: 同一幂等键对应不同请求")
)

func (s *Store) key(subject, key string) string { return s.prefix + "idem:" + subject + ":" + key }

// Begin 尝试占用幂等键：
//   - 首次请求：返回占用令牌，调用方执行后必须以该令牌调用 Complete、Commit 或 Abandon；
//   - 同一请求已完成：返回缓存响应；
//   - 同一请求已提交：返回原占用令牌与 Committed 响应；重新生成响应只读，并发的重放先 Complete 者保存结果；
//   - 同一请求处理中 / 不同请求复用键：返回 ErrInFlight / ErrReused。
func (s *Store) Begin(ctx context.Context, subject, key, fingerprint string) (token string, cached *Response, err error) {
	k := s.key(subject, key)
	token = newToken()
	for {
		ok, err := s.rdb.SetNX(ctx, k, "P:"+fingerprint+":"+token, s.InFlightTTL).Result()
		if err != nil {
			return "", nil, fmt.Errorf("idempotency: 占用 %s: %w", k, err)
		}
		if ok {
			return token, nil, nil
		}
		v, err := s.rdb.Get(ctx, k).Result()
		if errors.Is(err, redis.Nil) {
			continue // 读取前记录恰好过期，重新占用
		}
		if err != nil {
			return "", nil, fmt.Errorf("idempotency: 读取 %s: %w", k, err)
		}
		return parse(v, fingerprint)
	}
}

func newToken() string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic(err) // crypto/rand 在受支持平台上不会失败
	}
	return hex.EncodeToString(b)
}

func parse(v, fingerprint string) (string, *Response, error) {
	state, rest, _ := strings.Cut(v, ":")
	if state == "P" {
		fp, _, _ := strings.Cut(rest, ":")
		if fp != fingerprint {
			return "", nil, ErrReused
		}
		return "", nil, ErrInFlight
	}
	fp, payload, _ := strings.Cut(rest, "\n")
	if fp != fingerprint {
		return "", nil, ErrReused
	}
	head, body, ok := strings.Cut(payload, "\n")
	if state == "C" && ok {
		return head, &Response{Body: []byte(body), Committed: true}, nil
	}
	status, err := strconv.Atoi(head)
	if state != "D" || !ok || err != nil {
		return "", nil, fmt.Errorf("idempotency: 记录格式损坏")
	}
	return "", &Response{Status: status, Body: []byte(body)}, nil
}

var (
	// 记录仍属于本次占用（处理中，或本令牌写下的已提交）时替换为新值。
	replaceScript = redis.NewScript(`local v = redis.call('GET', KEYS[1])
if v == ARGV[1] or (v and string.sub(v, 1, #ARGV[2]) == ARGV[2]) then
  redis.call('SET', KEYS[1], ARGV[3], 'PX', ARGV[4]) return 1 end
return 0`)
	abandonScript = redis.NewScript(`if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0`)
)

// Complete 保存确定性结果（2xx、4xx），已提交记录重新生成响应后也用它保存。返回 false 表示本次占用已过期或被替换，结果未缓存。
func (s *Store) Complete(ctx context.Context, subject, key, fingerprint, token string, r Response) (bool, error) {
	done := "D:" + fingerprint + "\n" + strconv.Itoa(r.Status) + "\n" + string(r.Body)
	return s.replace(ctx, subject, key, fingerprint, token, done, "保存结果")
}

// Commit 标记写入已提交、响应还没生成，data 是重新生成响应所需的数据，记录保留 DoneTTL。
// 之后同键重试由 Begin 返回 Committed 响应，不再执行写入；Abandon 也删不掉这条记录。
func (s *Store) Commit(ctx context.Context, subject, key, fingerprint, token string, data []byte) (bool, error) {
	return s.replace(ctx, subject, key, fingerprint, token, "C:"+fingerprint+"\n"+token+"\n"+string(data), "标记已提交")
}

func (s *Store) replace(ctx context.Context, subject, key, fingerprint, token, value, action string) (bool, error) {
	n, err := replaceScript.Run(ctx, s.rdb, []string{s.key(subject, key)},
		"P:"+fingerprint+":"+token, "C:"+fingerprint+"\n"+token+"\n", value, s.DoneTTL.Milliseconds()).Int()
	if err != nil {
		return false, fmt.Errorf("idempotency: %s: %w", action, err)
	}
	return n == 1, nil
}

// InFlight 报告该主体的幂等键是否仍有处理中的请求（含结果未知、尚未过期的占用），用于按请求号查询结果。
func (s *Store) InFlight(ctx context.Context, subject, key string) (bool, error) {
	v, err := s.rdb.Get(ctx, s.key(subject, key)).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("idempotency: 读取 %s: %w", s.key(subject, key), err)
	}
	return strings.HasPrefix(v, "P:"), nil
}

// Abandon 在 5xx 或超时后释放本次占用，允许客户端用同一键重试。
func (s *Store) Abandon(ctx context.Context, subject, key, fingerprint, token string) error {
	if err := abandonScript.Run(ctx, s.rdb, []string{s.key(subject, key)}, "P:"+fingerprint+":"+token).Err(); err != nil {
		return fmt.Errorf("idempotency: 释放: %w", err)
	}
	return nil
}
