# 源码来源与许可证

CartPilot 的直接来源为 [Zesadv7/voyacart-agent](https://github.com/Zesadv7/voyacart-agent/tree/8fea70cfde094c29b122e52ae2bcb98c5b98cd71)，保留 Git 历史和原有许可。以下为上游来源记录。

Voyacart 是以 Go 微服务和三端 React 为核心的多商家电商平台。2026 年 11 月完成 Go 重构与业务验收，随后整理为独立的公开源码树。

- 项目源自 [Voyacart 原始工程](https://github.com/wudilyy999/voyacart-agent)，原始源码参考版本为 `264ef633e3cd0b431e06e941e89136379eb46022`。
- Go 重构完成并验收的开发版本为 `2ccab21`（2026-11-21）。公开版发布与自动化验收基线为 `7f81cbd`（2026-11-23）。这些编号用于标识历史本地验收版本。
- 当前提交采用实际提交时间和作者，保留 [MIT 许可证](LICENSE) 与第三方素材的原始许可声明。
- 商品数据含合成目录及 Amazon ESCI 派生资料，来源与许可见 [数据卡](docs/数据卡/ESCI目录数据卡.md) 和 [ESCI LICENSE/NOTICE](third_party/esci-data/README.md)。
- 前端商品图片来源与使用条件见 [图片来源说明](web/packages/ui/public/products/README.md)。

上游发布范围含 Go 领域服务、网关与三端应用。CartPilot 在这一基线上实现 Java 服务和 AgentScope 工具。运行数据库、口令、模型凭据、浏览器会话及原始诊断文件均属于本地运行资料。CartPilot 的入口与复核命令见 [Java 工程走读](docs/面试演示/Java工程走读.md)。
