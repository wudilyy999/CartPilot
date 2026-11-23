#!/bin/bash
# 先核对 Agent 位点，再完成平台主题与组初始化。操作步骤见 docs/platform/Agent消费组迁移.md。
set -euo pipefail
ADMIN="sh /home/rocketmq/rocketmq-5.3.3/bin/mqadmin"
NS=rocketmq-namesrv:9876
if (( $# > 1 )) || { (( $# == 1 )) && [[ $1 != --plan && $1 != --migrate-stopped && $1 != --rollback-stopped && $1 != --adopt-reviewed ]]; }; then
  echo "用法: topics.sh [--plan | --migrate-stopped | --rollback-stopped | --adopt-reviewed]" >&2
  exit 2
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
lib=/home/rocketmq/rocketmq-5.3.3/lib
javac -encoding UTF-8 -cp "$lib/*" -d "$tmp" /AgentOffsets.java /LegacyReceipt.java
java -Xms32m -Xmx128m -cp "$tmp:$lib/*" AgentOffsets "${1:-bootstrap}" "$tmp/verified-topics"
[[ $# == 0 ]] || exit 0  # 显式运维模式仅针对 Agent，默认入口继续完成平台其余初始化。
mapfile -t verified < "$tmp/verified-topics"

# 5.3.3 的 mqadmin 会打印异常后返回 0。单主命令必须有成功回执。
admin_write() {
  local kind=$1 reply
  shift
  reply=$($ADMIN "$@")
  if ! grep -Fxq "create $kind to rocketmq-broker:10911 success." <<< "$reply"; then
    printf 'mqadmin 缺少成功回执: %s\n' "$reply" >&2
    return 1
  fi
}
create() {
  local topic
  for topic in "${verified[@]}"; do [[ $topic != "$1" ]] || return 0; done
  admin_write topic updateTopic -n "$NS" -b rocketmq-broker:10911 -t "$1" -r 8 -w 8 -a "+message.type=$2" > /dev/null
  echo "topic $1 ($2)"
}
for t in vc_order vc_payment vc_aftersale vc_logistics vc_merchant; do create "$t" FIFO; done
for t in vc_order_delay vc_aftersale_delay; do create "$t" DELAY; done
for t in vc_product vc_stock vc_flash vc_coupon vc_review vc_notify vc_binlog_order vc_binlog_product vc_binlog_inventory vc_binlog_marketing; do create "$t" NORMAL; done
# broker 关闭了自动创建消费组：所有消费组在这里显式创建。原消费组保持顺序消费（-o true），
# 否则订阅 FIFO 主题时同一 message group 的消息会被并发投递，顺序语义失效。cg_test 供集成测试使用。
# 最大重投 16 次（-r 16）必须等于 pkg/mq 的 MaxAttempts（单元测试校验）：消费端在第 16 次投递仍失败时写本服务死信表；
# 按 5.3.3 源码 broker 还会再投一次（maxAttempts = -r + 1），作为写死信失败的补救，之后才进入无人消费的 %DLQ%{group}。
for g in cg_order cg_inventory cg_inventory_return cg_inventory_product cg_marketing cg_settlement cg_notify cg_payment cg_cart cg_stat cg_aftersale cg_product cg_search cg_cache_invalidator cg_order_view cg_test; do
  admin_write "subscription group" updateSubGroup -n "$NS" -b rocketmq-broker:10911 -g "$g" -o true -r 16 > /dev/null
  echo "group $g (orderly, retry 16)"
done

# 秒杀专属组只订阅普通主题，不需要 broker 的顺序消费锁。
for g in cg_order_flash cg_marketing_flash; do
  admin_write "subscription group" updateSubGroup -n "$NS" -b rocketmq-broker:10911 -g "$g" -o false -r 16 > /dev/null
  # 集群更新命令可能仅打印单 Broker 异常；必须回查实际配置。
  config=$($ADMIN getConsumerConfig -n "$NS" -g "$g")
  printf '%s\n' "$config" | awk -v group="$g" '
    $1=="groupName" && $3==group { groups++ }
    $1=="consumeEnable" && $3=="true" { enabled++ }
    $1=="consumeMessageOrderly" && $3=="false" { normal++ }
    $1=="retryMaxTimes" && $3=="16" { retry++ }
    END { exit !(groups>0 && enabled==groups && normal==groups && retry==groups) }'
  echo "group $g (normal, retry 16, verified)"
done
