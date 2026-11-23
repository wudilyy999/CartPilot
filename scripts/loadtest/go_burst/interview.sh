#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 1 || ( $1 != voyacart-demo && $1 != vc-module-close ) ]]; then
  echo "用法: bash scripts/loadtest/go_burst/interview.sh voyacart-demo" >&2
  exit 2
fi
project=$1
network=${project}_default
cd "$(dirname "$0")/../../.."

# 从正在运行的指定项目定位服务、架构与三个所需的只读文件。
echo "演示版本 $(git rev-parse --short HEAD)"
for svc in mysql user buyer-gateway order inventory; do
  cid=$(docker ps -q --filter "label=com.docker.compose.project=$project" --filter "label=com.docker.compose.service=$svc")
  if [[ -z "$cid" || "$cid" == *$'\n'* ]]; then
    echo "$project 缺少唯一运行中的 $svc" >&2
    exit 1
  fi
  [[ $(docker inspect -f "{{with index .NetworkSettings.Networks \"$network\"}}joined{{end}}" "$cid") == joined ]]
  echo "  $svc $(docker inspect -f '{{.Image}}' "$cid")"
  case "$svc" in
    mysql) mysql_cid=$cid ;;
    user) user_cid=$cid ;;
    buyer-gateway) gateway_cid=$cid ;;
  esac
done
[[ $(docker network inspect -f '{{index .Labels "com.docker.compose.project"}}' "$network") == "$project" ]]
image=$(docker inspect -f '{{.Image}}' "$gateway_cid")
arch=$(docker image inspect -f '{{.Architecture}}' "$image")
echo "项目 ${project}；买家网关宿主映射 $(docker port "$gateway_cid" 8080/tcp)；运行架构 linux/$arch"

mounts=()
for secret in mysql_root_password pii_key pii_mac_key; do
  cid=$user_cid
  if [[ $secret == mysql_root_password ]]; then cid=$mysql_cid; fi
  source_path=$(docker inspect -f "{{range .Mounts}}{{if eq .Destination \"/run/secrets/$secret\"}}{{.Source}}{{end}}{{end}}" "$cid")
  if [[ ! -f "$source_path" ]]; then
    echo "本机缺少项目挂载的 $secret 文件" >&2
    exit 1
  fi
  mounts+=(--mount "type=bind,source=$source_path,target=/fixture/secrets/$secret,readonly")
done

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
CGO_ENABLED=0 GOOS=linux GOARCH="$arch" go test -mod=readonly -tags interview -c -o "$work/interview" ./scripts/loadtest/go_burst
chmod 0555 "$work/interview"
docker run --rm --pull=never --read-only --tmpfs /tmp --network "$network" \
  --label "voyacart.interview.project=$project" --cap-drop=ALL \
  "${mounts[@]}" --mount "type=bind,source=$work/interview,target=/interview,readonly" \
  --entrypoint /interview "$image" -test.run '^TestInterviewDemo$' -test.v -test.timeout 3m
