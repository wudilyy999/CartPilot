FROM node:24-alpine@sha256:06d7adf3e0ef61a13f1d28682726366f97a15aa1888c934d3ecec86c33918b53 AS build
WORKDIR /src/web
# 单独缓存工作区依赖，页面源码改动不重新安装依赖。
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
COPY web/apps/admin/package.json ./apps/admin/package.json
COPY web/apps/buyer/package.json ./apps/buyer/package.json
COPY web/apps/merchant/package.json ./apps/merchant/package.json
COPY web/packages/agent-ui/package.json ./packages/agent-ui/package.json
COPY web/packages/api-client/package.json ./packages/api-client/package.json
COPY web/packages/contracts/package.json ./packages/contracts/package.json
COPY web/packages/ui/package.json ./packages/ui/package.json
COPY web/mock-server/package.json ./mock-server/package.json
RUN --mount=type=cache,id=voyacart-pnpm-store,target=/pnpm/store,sharing=locked \
    corepack enable && pnpm install --frozen-lockfile --store-dir /pnpm/store
COPY web/ .
ARG WEB_APP
RUN pnpm --filter "@voyacart/$WEB_APP" build && cp -R "apps/$WEB_APP/dist" /out

FROM nginxinc/nginx-unprivileged:1.28-alpine@sha256:7377697a821c131a924a7105fafbe7414db4e9fcc77a6f08f776f33f141ec3f8
LABEL io.voyacart.platform-build="true"
COPY --link --from=build /out/ /usr/share/nginx/html/
COPY deploy/compose/web.conf.template /etc/nginx/templates/default.conf.template
ENV NGINX_ENVSUBST_FILTER=^VC_
