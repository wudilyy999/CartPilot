# ---- Go 平台（docs/platform）----
COMPOSE := docker compose -f deploy/compose/docker-compose.yml
PLATFORM_COMPOSE := $(COMPOSE) -f deploy/compose/docker-compose.platform.yml --profile infra --profile core --profile ai --profile web
ifeq ($(VC_OBSERVE),1)
PLATFORM_COMPOSE += -f deploy/compose/docker-compose.observability.yml --profile obs
PLATFORM_OBSERVERS := collector jaeger prometheus grafana
endif
PLATFORM_SECRETS_DIR := $(abspath $(or $(VC_LOCAL_SECRETS_DIR),deploy/compose/secrets))
PLATFORM_BUILDER := voyacart-platform-local
PLATFORM_IMAGE_PRUNE := docker image prune --force --filter 'label=io.voyacart.platform-build=true'

.PHONY: secrets infra infra-down platform-secrets platform-up platform-down go-test go-test-short go-vet go-test-mq
# 生成本地随机密钥（已存在则保留）。
secrets:
	@mkdir -p deploy/compose/secrets && chmod 700 deploy/compose/secrets
	@for f in mysql_root_password objectstore_secret_key; do \
	  test -s deploy/compose/secrets/$$f || (openssl rand -hex 24 > deploy/compose/secrets/$$f && echo "created $$f"); \
	  chmod 644 deploy/compose/secrets/$$f; \
	done

infra: secrets
	$(COMPOSE) --profile infra up -d
	$(COMPOSE) --profile infra up --exit-code-from redis-cluster-init redis-cluster-init
	$(COMPOSE) --profile infra up --exit-code-from rocketmq-topics rocketmq-topics

infra-down:
	$(COMPOSE) --profile infra down

platform-secrets:
	go run ./cmd/platform-secrets "$(PLATFORM_SECRETS_DIR)"

# 秒杀消费组首次切换/回滚前，须停止新活动并让预约、回补和事件收敛。
.PHONY: platform-flash-cutover-check
define PLATFORM_FLASH_CUTOVER_CHECK
pending=$$(VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) exec -T mysql sh -c 'MYSQL_PWD="$$(cat /run/secrets/mysql_root_password)" mysql -uroot -N -e "SELECT (SELECT COUNT(*) FROM marketing_db.flash_activity_sku WHERE status IN (\"approved\",\"active\",\"frozen\",\"allocating\",\"returning\"))+(SELECT COUNT(*) FROM marketing_db.flash_reservation WHERE status=\"queued\" OR release_pending=TRUE)+(SELECT COUNT(*) FROM marketing_db.outbox WHERE topic=\"vc_flash\" AND status=0)+(SELECT COUNT(*) FROM order_db_0.outbox WHERE topic=\"vc_flash\" AND status=0)"'); \
  if [ "$$pending" != 0 ]; then echo "秒杀切换暂缓：活动或预约事件尚未收敛 ($$pending)"; exit 1; fi
endef

platform-flash-cutover-check:
	@set -e; $(PLATFORM_FLASH_CUTOVER_CHECK)

# 独立构建器保留有限依赖缓存；构建后回收无引用的旧镜像。
.PHONY: platform-build platform-image-clean
platform-build:
	@if ! docker buildx inspect "$(PLATFORM_BUILDER)" >/dev/null 2>&1; then \
	  docker buildx create --name "$(PLATFORM_BUILDER)" --driver docker-container --driver-opt default-load=true --buildkitd-config deploy/compose/buildkitd.toml; \
	fi
	@set -e; \
	  docker buildx inspect "$(PLATFORM_BUILDER)" | grep -q '^Driver:[[:space:]]*docker-container'; \
	  status=0; \
	  docker buildx inspect --bootstrap "$(PLATFORM_BUILDER)" >/dev/null; \
	  VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) build --builder "$(PLATFORM_BUILDER)" platform-migrate buyer-web merchant-web admin-web || status=$$?; \
	  docker buildx prune --builder "$(PLATFORM_BUILDER)" --max-used-space 6GB --reserved-space 1GB --min-free-space 8GB --all --force || status=$$?; \
	  $(PLATFORM_IMAGE_PRUNE) || status=$$?; \
	  exit $$status

platform-image-clean:
	$(PLATFORM_IMAGE_PRUNE)

platform-up: platform-secrets
	$(MAKE) platform-build
	@set -e; \
	  old=$$(VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) ps -a -q marketing); \
	  if [ -n "$$old" ] && ! docker inspect --format '{{range .Config.Env}}{{println .}}{{end}}' "$$old" | grep -q '^VC_FLASH_MQ_POLLERS='; then \
	    $(PLATFORM_FLASH_CUTOVER_CHECK); \
	    VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) run --rm --no-deps rocketmq-topics; \
	  fi
	VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) stop buyer-web merchant-web admin-web buyer-gateway merchant-gateway admin-gateway paymock carriermock agent llm-gateway user merchant product inventory order marketing payment cart notify settlement logistics aftersale search
	VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) run --rm platform-migrate
	VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) up -d --wait buyer-web merchant-web admin-web agent search carriermock $(PLATFORM_OBSERVERS)
	$(MAKE) platform-image-clean

platform-down:
	VC_LOCAL_SECRETS_DIR="$(PLATFORM_SECRETS_DIR)" $(PLATFORM_COMPOSE) down

go-vet:
	go vet ./...

# 需要 Docker：仓储测试通过 testcontainers 启动 MySQL 与 Redis。
go-test:
	go test -race ./...

go-test-short:
	go test -race -short ./...

# 需要真实 RocketMQ 的集成测试：Proxy 返回容器内主机名，测试必须在编排网络内运行。
go-test-mq:
	docker run --rm --network voyacart_default -v $(CURDIR):/src -w /src -v $(shell go env GOMODCACHE):/go/pkg/mod \
	  -e GOFLAGS=-mod=mod -e VC_TEST_MQ_ENDPOINT=rocketmq-broker:8081 golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c go test -count=1 -v -run 'RocketMQ|PublishConsume' ./pkg/mq/

K8S_RENDER_DIR ?= eval/verification/k8s-render
.PHONY: k8s-render
k8s-render:
	python3 deploy/k8s/render.py "$(K8S_RENDER_DIR)" $(if $(K8S_PLATFORM_IMAGE),--platform-image "$(K8S_PLATFORM_IMAGE)")
	kubectl kustomize "$(K8S_RENDER_DIR)" > /dev/null
