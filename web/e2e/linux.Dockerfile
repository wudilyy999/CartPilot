ARG IMAGE_REGISTRY=docker.io/library
FROM ${IMAGE_REGISTRY}/node:24-bookworm-slim
WORKDIR /test
RUN apt-get update && apt-get install -y --no-install-recommends chromium fonts-noto-cjk && rm -rf /var/lib/apt/lists/*
RUN npm install --no-audit --no-fund playwright-core@1.65.1
COPY web/e2e web/e2e
COPY web/apps/buyer/src/routeTree.gen.ts web/apps/buyer/src/routeTree.gen.ts
COPY web/apps/merchant/src/routeTree.gen.ts web/apps/merchant/src/routeTree.gen.ts
COPY web/apps/admin/src/routeTree.gen.ts web/apps/admin/src/routeTree.gen.ts
ENV CARTPILOT_BROWSER_EXECUTABLE=/usr/bin/chromium
CMD ["node", "web/e2e/java-platform.mjs", "--compose", "--pages"]
