# GitHub 自动化验证

需求是检查公开 Go 版本的 GitHub Actions 并修复失败或遗漏，验证后更新 main。

## Go 平台发布基线

2026-11-23 公开 Go 版本 `7f81cbd` 完成全部适用自动化检查；Go 全量 race、vet、Compose 与 K8s 渲染、三端前端类型检查、测试和构建均通过。Go 平台工作流加入 main 推送触发，保留 PR 路径范围与手动触发。旧验收编号用于本地记录追溯，定版以当前 [Actions](https://github.com/Zesadv7/voyacart-agent/actions) 运行结果为准。

清理后的仓库统一使用 [Go 自动化验证](../../../.github/workflows/go-platform.yml)，其中包含独立 Python 运维与验收工具回归、凭据扫描和 Go Agent 的业务与安全契约回归。真实模型评测仍须由操作者按预算与配置调用。
