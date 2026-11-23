#!/bin/sh
set -eu

if [ -n "${VC_MYSQL_SCHEMA:-}" ]; then
  password=$(cat /run/secrets/mysql_app_password)
  case "$VC_MYSQL_SCHEMA:$password" in
    *[!a-z0-9_:]*|*:) echo "本地应用数据库配置不合法" >&2; exit 1 ;;
  esac
  export VC_MYSQL_DSN="$VC_MYSQL_SCHEMA:$password@tcp(mysql:3306)/$VC_MYSQL_SCHEMA"
  if [ "${VC_ORDER_FAST_SQL:-false}" = true ]; then
    export VC_MYSQL_DSN="$VC_MYSQL_DSN?interpolateParams=true"
  fi
fi
exec "$@"
