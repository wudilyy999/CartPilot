#!/usr/bin/env bash
# 创建并回收本次专用项目；不接受现有项目名、Compose 覆盖或外部 Broker 地址。
set -euo pipefail
cd "$(dirname "$0")"
project="vc-cutover-test-$(uuidgen | tr '[:upper:]' '[:lower:]')"
dc=(docker compose -p "$project" -f ../../docker-compose.yml --profile infra)
bin=$(mktemp -d)
cleanup() {
  rm -rf "$bin"
  "${dc[@]}" down --volumes
}
trap cleanup EXIT
mkdir "$bin/evidence"
chmod 0777 "$bin/evidence"  # 临时父目录仅本用户可访问，容器内 uid 3000 写入夹具
CGO_ENABLED=0 GOOS=linux GOARCH=$(docker version -f '{{.Server.Arch}}') go build -o "$bin/subscribers" subscribers.go
"${dc[@]}" up -d --no-build --pull never --wait rocketmq-broker
"${dc[@]}" run --rm --no-deps -T rocketmq-topics
"${dc[@]}" run --rm --no-deps -T -e CUTOVER_FIXTURE=disposable \
  -v "$bin/evidence:/cutover-evidence" -v "$bin/subscribers:/subscribers:ro" -v "$PWD:/cases:ro" --entrypoint bash rocketmq-topics -ec '
    lib="$ROCKETMQ_HOME/lib/*"
    tmp=$(mktemp -d)
    javac -encoding UTF-8 -cp "$lib" -d "$tmp" /AgentOffsets.java /LegacyReceipt.java /cases/*.java
    java -Xmx192m -cp "$tmp:$lib" CutoverCases'
