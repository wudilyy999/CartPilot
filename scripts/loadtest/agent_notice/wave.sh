#!/usr/bin/env bash
# 在已运行的隔离栈上生成已发货订单，再同步发起有资格触发物流提醒的请求。
set -euo pipefail
count=${1:-1000}
[[ "$count" =~ ^[0-9]+$ ]] && (( count>=1 && count<=1000 )) || exit 2
cd "$(dirname "$0")/../../.."
project=vc-module-close
network=${project}_default
[[ $(docker network inspect -f '{{index .Labels "com.docker.compose.project"}}' "$network") == "$project" ]]
image=$(docker inspect -f '{{.Image}}' "$project-buyer-gateway-1")
arch=$(docker image inspect -f '{{.Architecture}}' "$image")
agent_container=$(docker inspect -f '{{.Id}}' "$project-agent-1")
agent_image=$(docker inspect -f '{{.Image}}' "$agent_container")
agent_rev=$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.revision"}}' "$agent_image")
[[ -n "$agent_rev" && "$agent_rev" != '<no value>' ]]
[[ -z ${VC_NOTICE_AGENT_REV:-} || $agent_rev == "$VC_NOTICE_AGENT_REV" ]]
echo "agent_revision=$agent_rev agent_image=$agent_image"
mounts=()
for pair in mysql/mysql_root_password user/pii_key user/pii_mac_key carriermock/carriermock_api_key; do
  service=${pair%/*}
  name=${pair#*/}
  container=$project-$service-1
  [[ $(docker inspect -f '{{index .Config.Labels "com.docker.compose.project"}} {{.State.Running}}' "$container") == "$project true" ]]
  source_path=$(docker inspect -f "{{range .Mounts}}{{if eq .Destination \"/run/secrets/$name\"}}{{.Source}}{{end}}{{end}}" "$container")
  [[ -f "$source_path" ]]
  mounts+=(--mount "type=bind,source=$source_path,target=/fixture/secrets/$name,readonly")
done
work=$(mktemp -d)
trap 'rm -r "$work"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -mod=readonly -p 4 -tags noticewave -c -o "$work/wave" ./scripts/loadtest/go_burst
chmod 0555 "$work/wave"
docker run --rm --pull=never --read-only --tmpfs /tmp --network "$network" --cap-drop=ALL \
  --env "VC_NOTICE_COUNT=$count" "${mounts[@]}" --mount "type=bind,source=$work/wave,target=/wave,readonly" \
  --entrypoint /wave "$image" -test.run '^TestNoticeWave$' -test.v -test.timeout 30m
[[ $(docker inspect -f '{{.Id}} {{.Image}} {{.State.Running}}' "$project-agent-1") == "$agent_container $agent_image true" ]]
