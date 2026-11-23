# Kubernetes 版本化迁移与发布等待

基线 `43a6aee`，实现 `3489ce0`。发布时传入不可变平台镜像摘要，环境和命令进入迁移 Job 规格。规格的 SHA-256 前 24 位决定名称。同一镜像和规格复用原 Job；镜像或模板变化时生成新 Job。本地预览有独立名称。见 [渲染器](../../../deploy/k8s/render.py)。

[发布入口](../../../deploy/k8s/release.py) 在指定上下文和命名空间预先渲染应用，提交迁移并按本次 Job 完整名称等待完成，成功才应用工作负载。申请失败、等待失败或超时直接返回。等待上限 42 分钟，失败 Job 可能到等待超时才返回。发布与回滚沿用 [内网操作说明](../../../deploy/k8s/README.md)；应用回滚另行评估数据库可逆性，每个命名空间串行发布。

四项发布流程短测通过。本地 Compose 配置解析及 kubectl kustomize 验证预览、两版固定摘要和同版重渲染，每版 20 个 Go Deployment 的镜像均与迁移一致。测试摘要仅作夹具。真实集群、拉取镜像、迁移执行及跨版发布待协调。[流程测试](../../../eval/verification/2026-11-20-soak-search-cache-k8s/k8s-tests.log) · [渲染输出](../../../eval/verification/2026-11-20-soak-search-cache-k8s/k8s-render.log) · [源码与证据指纹](../../../eval/verification/2026-11-20-soak-search-cache-k8s/SHA256SUMS)
