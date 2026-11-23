// Package buyerevents 投递不含业务正文的买家通知；浏览器收到后重新读取有权限的视图。
package buyerevents

import (
	"context"
	"strconv"

	"github.com/redis/go-redis/v9"
)

const RetentionMS = 24 * 60 * 60 * 1000

func Key(prefix string, uid int64) string {
	return prefix + "evt:user:{" + strconv.FormatInt(uid, 10) + "}"
}

// 服务侧发件箱可能在 Redis 成功后、SQL 提交前重试。检查和写入同槽原子执行。
var appendEvent = redis.NewScript(`
if redis.call('EXISTS', KEYS[2]) == 1 then return 0 end
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
redis.call('XADD', KEYS[1], 'MAXLEN', '1000', '*', 'type', ARGV[1])
redis.call('XTRIM', KEYS[1], 'MINID', string.format('%.0f-0', now - tonumber(ARGV[2])))
redis.call('PEXPIRE', KEYS[1], ARGV[2])
redis.call('SET', KEYS[2], '1', 'PX', ARGV[2])
return 1
`)

func Publish(ctx context.Context, rdb redis.Cmdable, prefix string, uid int64, id, typ string) error {
	key := Key(prefix, uid)
	return appendEvent.Run(ctx, rdb, []string{key, key + ":sent:" + id}, typ, RetentionMS).Err()
}
