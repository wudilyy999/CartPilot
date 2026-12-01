ARG IMAGE_REGISTRY=docker.io/library
FROM ${IMAGE_REGISTRY}/node:24-bookworm-slim AS build
WORKDIR /src
RUN npm install -g pnpm@12.11.2
COPY web/ .
ARG SIDE
RUN pnpm install --frozen-lockfile && pnpm --filter @cartpilot/${SIDE} build && cp -r apps/${SIDE}/dist /site
FROM ${IMAGE_REGISTRY}/nginx:stable-alpine
COPY --from=build /site/ /usr/share/nginx/html/
COPY deploy/web/nginx.conf /etc/nginx/conf.d/default.conf
