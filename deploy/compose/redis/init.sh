#!/bin/sh
set -eu
if redis-cli -h redis-1 cluster info | grep -q 'cluster_state:ok'; then
  echo "cluster already formed"
  exit 0
fi
redis-cli --cluster create redis-1:6379 redis-2:6379 redis-3:6379 redis-4:6379 redis-5:6379 redis-6:6379 \
  --cluster-replicas 1 --cluster-yes
for i in $(seq 1 30); do
  if redis-cli -h redis-1 cluster info | grep -q 'cluster_state:ok'; then
    echo "cluster ok"
    exit 0
  fi
  sleep 1
done
echo "cluster not ok after 30s" >&2
redis-cli -h redis-1 cluster info >&2
exit 1
