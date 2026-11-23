#!/bin/sh
# 买家网关收藏键迁移，只用于单机 Redis。先停止所有收藏写入，等在途请求结束，
# 备份 Redis 后再运行；完成并核对数据后，才启动使用目标键格式的网关。
# 用法：R='redis-cli -h <主机> -p <端口>' P='vc:' sh scripts/ops/migrate_fav_keys.sh forward|rollback
# R 默认 redis-cli，P 默认 vc:（网关键前缀），密码用 REDISCLI_AUTH 传入。
# redis-cli 必须支持 -e（命令出错时返回非零）；账号须能执行 INFO、SCAN 和迁移 Lua。
set -euf
R=${R:-redis-cli}
P=${P:-vc:}

case ${1:-} in
forward)
	src_fav="${P}fav:" src_fav_end="" src_price="${P}favprice:" src_price_end=""
	dst_fav="${P}{u:" dst_fav_end="}:fav" dst_price="${P}{u:" dst_price_end="}:favprice"
	;;
rollback)
	src_fav="${P}{u:" src_fav_end="}:fav" src_price="${P}{u:" src_price_end="}:favprice"
	dst_fav="${P}fav:" dst_fav_end="" dst_price="${P}favprice:" dst_price_end=""
	;;
*)
	echo "用法: R='redis-cli -h <主机> -p <端口>' P='vc:' sh $0 forward|rollback" >&2
	exit 2
	;;
esac

info=$($R -e --raw INFO cluster)
if ! printf '%s\n' "$info" | tr -d '\r' | grep -qx 'cluster_enabled:0'; then
	echo "迁移只支持单机 Redis，未扫描或修改任何键" >&2
	exit 1
fi

# KEYS：来源收藏、来源价格、目标收藏、目标价格。
# 单用户原子执行，先合并价格、再合并收藏，目标已有的值不覆盖，两步成功才删来源。
# Lua 出错不会撤销已写入的目标数据；保留来源，同方向重跑即可补齐。
merge='
local prices = redis.call("HGETALL", KEYS[2])
local favs = redis.call("ZRANGE", KEYS[1], 0, -1, "WITHSCORES")
local known = {}
for i = 1, #prices, 2 do known[prices[i]] = true end
for i = 1, #favs, 2 do
  local member = favs[i]
  if not known[member] and redis.call("HEXISTS", KEYS[4], member) == 0 then
    return redis.error_reply("缺少收藏价: " .. member)
  end
end
for i = 1, #prices, 2 do redis.call("HSETNX", KEYS[4], prices[i], prices[i + 1]) end
for i = 1, #favs, 2 do redis.call("ZADD", KEYS[3], "NX", favs[i + 1], favs[i]) end
redis.call("DEL", KEYS[1], KEYS[2])
return #favs / 2 .. " " .. #prices / 2'

# 两类来源键都扫描，兼容 11-17 旧脚本中断后只留下一类的情况。
# 转义 Redis MATCH 元字符，以键前缀的字面值匹配；逐行解析（前缀可含空格）。
fav_pattern=$(printf '%s' "$src_fav" | sed 's/[][?*\\]/\\&/g')
price_pattern=$(printf '%s' "$src_price" | sed 's/[][?*\\]/\\&/g')
fav_keys=$($R -e --scan --pattern "$fav_pattern*$src_fav_end")
price_keys=$($R -e --scan --pattern "$price_pattern*$src_price_end")
users=$(
	while IFS= read -r key; do [ -n "$key" ] || continue; uid=${key#"$src_fav"}; printf '%s\n' "${uid%"$src_fav_end"}"; done <<EOF
$fav_keys
EOF
	while IFS= read -r key; do [ -n "$key" ] || continue; uid=${key#"$src_price"}; printf '%s\n' "${uid%"$src_price_end"}"; done <<EOF
$price_keys
EOF
)
users=$(printf '%s\n' "$users" | LC_ALL=C sort -u)
n=0
while IFS= read -r uid; do
	case $uid in
	'') continue ;;
	*[!0-9]*) echo "来源键用户编号不合法：$uid" >&2; exit 1 ;;
	esac
	moved=$($R -e --raw EVAL "$merge" 4 "$src_fav$uid$src_fav_end" "$src_price$uid$src_price_end" "$dst_fav$uid$dst_fav_end" "$dst_price$uid$dst_price_end") || {
		echo "用户 $uid 迁移失败；检查错误后同方向重跑" >&2
		exit 1
	}
	echo "用户 $uid：收藏 ${moved% *} 条，价格 ${moved#* } 条"
	n=$((n + 1))
done <<EOF
$users
EOF
echo "$1 完成，共 $n 个用户"
