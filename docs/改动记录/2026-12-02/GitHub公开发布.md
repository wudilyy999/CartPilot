# GitHub 公开发布

## 公共仓库

CartPilot 已发布到 [wudilyy999/CartPilot](https://github.com/wudilyy999/CartPilot)，默认分支为 `main`，提交为 `1cd47fed36902328c4b66e6cada2c37d7913894a`。仓库保留 MIT 许可证、上游来源和原始 Git 历史。GitHub 话题包含 Java、Spring Boot、AgentScope、电商、React、MySQL 与 H2。

发布前检查了工作树和 `upstream/main..HEAD` 的 30 个历史提交，没有把运行数据库、`eval/verification/`、`var/`、`target/`、密钥或凭据文件纳入版本库。工作流中的本地演示密码与 TOTP 向量只用于隔离验收。

## 发布产物

[v1.0.0](https://github.com/wudilyy999/CartPilot/releases/tag/v1.0.0) 包含可运行 JAR、源码包、验收摘要和长时运行汇总。源码包来自提交 `1cd47fe`，已在独立目录离线构建。

## 托管 CI

首次推送触发了 [Java platform 运行](https://github.com/wudilyy999/CartPilot/actions/runs/46800662207)。后端、MySQL 和页面联调三个作业均在启动前失败，GitHub 注解为账号计费锁定，未执行项目命令。这不提供远端通过结论；本地对应验证据见[验收摘要](https://github.com/wudilyy999/CartPilot/releases/download/v1.0.0/acceptance.json)。

## 旧仓库

原 `wudilyy999/voyacart-agent` 已按要求删除，访问返回 404。上游 `Zesadv7/voyacart-agent` 未受影响，仍是本项目固定的基线来源。