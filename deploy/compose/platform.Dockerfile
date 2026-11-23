FROM golang:1.27.3-alpine@sha256:b8c9b82affbbb82a020bbcf998dad2ba9516944ac7e883524642a481a9505e9c AS build
WORKDIR /src
ENV CGO_ENABLED=0
COPY go.mod go.sum ./
COPY api api
COPY pkg pkg
COPY services services
COPY gateways gateways
COPY cmd cmd
RUN --mount=type=cache,id=voyacart-go-mod,target=/go/pkg/mod,sharing=locked \
    --mount=type=cache,id=voyacart-go-build,target=/root/.cache/go-build \
    set -eu; mkdir /out; \
    for entry in services/*/cmd gateways/* cmd/*; do \
      name=${entry##*/}; \
      if [ "$name" = cmd ]; then parent=${entry%/*}; name=${parent##*/}; fi; \
      go build -p 4 -mod=readonly -trimpath -ldflags='-s -w' -o "/out/$name" "./$entry"; \
    done; \
    for entry in services/*/migrations gateways/admin-gateway/migrations cmd/paymock/migrations; do mkdir -p "/sql/${entry%/migrations}"; cp -R "$entry" "/sql/${entry%/migrations}/"; done

FROM alpine:3.23@sha256:ff7f0c727dd796aa36787bfcd9a64bf35a6ce72a73451b3359fde849b6703d63
# 每个服务的二进制独立复用镜像层，单个服务改动不再重新保留整套二进制层。
LABEL io.voyacart.platform-build="true"
COPY --link --from=build /out/admin-gateway /usr/local/bin/admin-gateway
COPY --link --from=build /out/aftersale /usr/local/bin/aftersale
COPY --link --from=build /out/agent /usr/local/bin/agent
COPY --link --from=build /out/buyer-gateway /usr/local/bin/buyer-gateway
COPY --link --from=build /out/carriermock /usr/local/bin/carriermock
COPY --link --from=build /out/cart /usr/local/bin/cart
COPY --link --from=build /out/inventory /usr/local/bin/inventory
COPY --link --from=build /out/llm-gateway /usr/local/bin/llm-gateway
COPY --link --from=build /out/logistics /usr/local/bin/logistics
COPY --link --from=build /out/marketing /usr/local/bin/marketing
COPY --link --from=build /out/merchant /usr/local/bin/merchant
COPY --link --from=build /out/merchant-gateway /usr/local/bin/merchant-gateway
COPY --link --from=build /out/notify /usr/local/bin/notify
COPY --link --from=build /out/order /usr/local/bin/order
COPY --link --from=build /out/payment /usr/local/bin/payment
COPY --link --from=build /out/paymock /usr/local/bin/paymock
COPY --link --from=build /out/platform-merchant-account /usr/local/bin/platform-merchant-account
COPY --link --from=build /out/platform-migrate /usr/local/bin/platform-migrate
COPY --link --from=build /out/platform-secrets /usr/local/bin/platform-secrets
COPY --link --from=build /out/product /usr/local/bin/product
COPY --link --from=build /out/search /usr/local/bin/search
COPY --link --from=build /out/settlement /usr/local/bin/settlement
COPY --link --from=build /out/user /usr/local/bin/user
COPY --link --from=build /sql/ /opt/voyacart/
COPY --link --chmod=755 deploy/compose/platform-entrypoint.sh /usr/local/bin/platform-entrypoint
# 新增服务时校验镜像包含构建阶段的全部程序。
RUN --mount=type=bind,from=build,source=/out,target=/expected,readonly \
    set -eu; for binary in /expected/*; do test -x "/usr/local/bin/${binary##*/}"; done
USER 65532:65532
ENTRYPOINT ["/usr/local/bin/platform-entrypoint"]
