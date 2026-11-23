package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/redis/go-redis/v9"
)

// 沿用已有集合，旧成员没有附加信息时视为永久。到期判断与移除在同次 Redis 调用内完成。
var riskMember = redis.NewScript(`
if redis.call('SISMEMBER',KEYS[1],ARGV[1])==0 then return 0 end
local raw=redis.call('HGET',KEYS[2],ARGV[1])
if raw then
 local m=cjson.decode(raw)
 if m.until_ms>0 and m.until_ms<=tonumber(ARGV[2]) then
  redis.call('SREM',KEYS[1],ARGV[1]);redis.call('HDEL',KEYS[2],ARGV[1]);return 0
 end
end
return 1`)

// 与状态索引一起保留最近 1000 条实际命中，裁决与修剪按同一个事件编号进行。
var riskHit = redis.NewScript(`
local id=redis.call('XADD',KEYS[1],'*','kind',ARGV[1],'subject',ARGV[2])
if redis.call('XLEN',KEYS[1])>1000 then
 local first=redis.call('XRANGE',KEYS[1],'-','+','COUNT',1)[1][1]
 redis.call('XDEL',KEYS[1],first);redis.call('HDEL',KEYS[2],first)
end
return id`)

type blockMeta struct {
	Reason string `json:"reason"`
	Actor  string `json:"created_by"`
	Until  int64  `json:"until_ms"`
}

var riskMutation = redis.NewScript(`
local op=ARGV[1]
local event=ARGV[2]
if event~='' then
 local hit=redis.call('XRANGE',KEYS[1],event,event,'COUNT',1)
 if #hit==0 then return -1 end
 if redis.call('HEXISTS',KEYS[2],event)==1 then return -2 end
 if op=='block' and (hit[1][2][2]~=ARGV[3] or hit[1][2][4]~=ARGV[4]) then return -3 end
end
if op=='dismiss' then redis.call('HSET',KEYS[2],event,'dismissed')
elseif op=='block' then
 redis.call('SADD',KEYS[3],ARGV[4]);redis.call('HSET',KEYS[4],ARGV[4],ARGV[5])
 if event~='' then redis.call('HSET',KEYS[2],event,'blocked') end
elseif op=='remove' then
 if redis.call('SREM',KEYS[3],ARGV[4])==0 then return -1 end
 redis.call('HDEL',KEYS[4],ARGV[4])
end
return 1`)

func (r *FlashRisk) Ops(ctx context.Context, op string, actor int64, raw []byte) (any, error) {
	var in opsapi.RiskInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return nil, errs.Invalid("风控参数格式错误")
	}
	kinds := []string{"user", "device", "ip"}
	base := r.prefix + "risk:"
	events := base + "events"
	states := events + ":state"
	now := r.now().UTC()
	items := []map[string]any{}
	switch op {
	case "risk-events":
		hits, err := r.rdb.XRevRange(ctx, events, "+", "-").Result()
		if err != nil {
			return nil, err
		}
		state, err := r.rdb.HGetAll(ctx, states).Result()
		if err != nil {
			return nil, err
		}
		if in.Type == "" || in.Type == "multi_account" {
			for _, hit := range hits {
				t, _, _ := strings.Cut(hit.ID, "-")
				ms, err := strconv.ParseInt(t, 10, 64)
				if err != nil {
					return nil, err
				}
				status := state[hit.ID]
				if status == "" {
					status = "open"
				}
				kind := hit.Values["kind"].(string)
				subject := hit.Values["subject"].(string)
				items = append(items, map[string]any{"id": hit.ID, "type": "multi_account", "subject": subject, "kind": kind, "detail": "秒杀资格请求超过每小时账号数上限", "status": status, "time": time.UnixMilli(ms).UTC()})
			}
		}
		total := len(items)
		items = items[min(total, in.Offset):min(total, in.Offset+in.Limit)]
		return map[string]any{"items": items, "total": total}, nil
	case "risk-blocklist", "risk-remove":
		for _, kind := range kinds {
			key := base + "block:" + kind
			values, err := r.rdb.SMembers(ctx, key).Result()
			if err != nil {
				return nil, err
			}
			slices.Sort(values)
			metadata, err := r.rdb.HGetAll(ctx, key+":meta").Result()
			if err != nil {
				return nil, err
			}
			for _, v := range values {
				id := fmt.Sprintf("%s.%x", kind, sha256.Sum256([]byte(v)))
				if op == "risk-remove" {
					if id == in.ID {
						return r.changeBlock(ctx, "remove", events, states, kind, v, "", "")
					}
					continue
				}
				var m blockMeta
				if data, ok := metadata[v]; ok {
					if err := json.Unmarshal([]byte(data), &m); err != nil {
						return nil, err
					}
				}
				if m.Until > 0 && m.Until <= now.UnixMilli() {
					// 旧服务只查集合。列出时也清理从未再访问的到期主体，Lua 重读防止误删刚续期的封禁。
					if err := riskMember.Run(ctx, r.rdb, []string{key, key + ":meta"}, v, now.UnixMilli()).Err(); err != nil {
						return nil, err
					}
					continue
				}
				row := map[string]any{"id": id, "kind": kind, "value": v, "reason": m.Reason, "created_by": m.Actor}
				if m.Until > 0 {
					row["expires_at"] = time.UnixMilli(m.Until).UTC()
				}
				items = append(items, row)
			}
		}
		if op == "risk-remove" {
			return nil, errs.NotFound
		}
	case "risk-add", "risk-dismiss":
		if strings.TrimSpace(in.Reason) == "" || utf8.RuneCountInString(in.Reason) > 500 {
			return nil, errs.Invalid("请填写处理原因")
		}
		if op == "risk-dismiss" {
			if in.ID == "" {
				return nil, errs.Invalid("缺少事件编号")
			}
			return r.changeBlock(ctx, "dismiss", events, states, "user", "", in.ID, "")
		}
		if !slices.Contains(kinds, in.Kind) || in.Value == "" || len(in.Value) > 128 {
			return nil, errs.Invalid("黑名单类型或值不合法")
		}
		if in.Kind == "user" {
			n, err := strconv.ParseInt(in.Value, 10, 64)
			if err != nil || n <= 0 || strconv.FormatInt(n, 10) != in.Value {
				return nil, errs.Invalid("账号编号不合法")
			}
		}
		if in.Kind == "ip" {
			ip, err := netip.ParseAddr(in.Value)
			if err != nil {
				return nil, errs.Invalid("IP 不合法")
			}
			in.Value = ip.String()
		}
		m := blockMeta{Reason: in.Reason, Actor: strconv.FormatInt(actor, 10)}
		if in.Expires != nil {
			if !in.Expires.After(now) {
				return nil, errs.Invalid("到期时间须晚于现在")
			}
			m.Until = in.Expires.UnixMilli()
		}
		data, err := json.Marshal(m)
		if err != nil {
			return nil, err
		}
		return r.changeBlock(ctx, "block", events, states, in.Kind, in.Value, in.EventID, string(data))
	case "risk-rules", "risk-rule":
		for _, rule := range []struct {
			kind, label string
			limit       int
		}{{"device", "同设备多账号", flashDeviceUsers}, {"ip", "同 IP 多账号", flashIPUsers}} {
			key := base + "rule:" + rule.kind
			if op == "risk-rule" {
				if in.ID != rule.kind {
					continue
				}
				if in.Enabled == nil || in.Threshold < 1 || in.Threshold > 10000 {
					return nil, errs.Invalid("请填写有效开关和 1–10000 的上限")
				}
				err := r.rdb.HSet(ctx, key, "enabled", *in.Enabled, "threshold", in.Threshold, "updated_by", strconv.FormatInt(actor, 10), "updated_at", now.Format(time.RFC3339Nano)).Err()
				return map[string]bool{"updated": true}, err
			}
			values, err := r.rdb.HGetAll(ctx, key).Result()
			if err != nil {
				return nil, err
			}
			row := map[string]any{"key": rule.kind, "label": rule.label, "description": "每小时允许申请秒杀资格的不同账号数", "unit": "个账号", "enabled": true, "threshold": rule.limit, "updated_by": "系统默认"}
			if len(values) > 0 {
				n, err := strconv.Atoi(values["threshold"])
				if err != nil {
					return nil, err
				}
				row["threshold"], row["enabled"], row["updated_by"], row["updated_at"] = n, values["enabled"] == "1", values["updated_by"], values["updated_at"]
			}
			items = append(items, row)
		}
		if op == "risk-rule" {
			return nil, errs.NotFound
		}
	default:
		return nil, errs.NotFound
	}
	return map[string]any{"items": items}, nil
}

func (r *FlashRisk) changeBlock(ctx context.Context, op, events, states, kind, value, event, meta string) (any, error) {
	key := r.prefix + "risk:block:" + kind
	n, err := riskMutation.Run(ctx, r.rdb, []string{events, states, key, key + ":meta"}, op, event, kind, value, meta).Int()
	if err != nil {
		return nil, err
	}
	switch n {
	case -1:
		return nil, errs.NotFound
	case -2:
		return nil, errs.Conflict("已处理")
	case -3:
		return nil, errs.Invalid("黑名单对象必须匹配原始风险事件")
	}
	return map[string]bool{"updated": true}, nil
}
