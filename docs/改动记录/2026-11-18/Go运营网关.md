# Go 运营网关：账号、审核、营销与待办

- 日期：2026-11-18（Asia/Shanghai）
- 起点：`d7ac996`，独立运营工作区。
- 关联代码版本：账号与持久化 `04cffee`；业务 RPC 接入 `f541c6e`。
- 需求：为 `/api/admin/v1` 建立 Go 网关，先提供运营账号、权限、审计、入驻决策、冻结、商品审核/下架、真实营销和待办；领域能力不足时明确标注，不用样例冒充运营数据。
- 范围：`gateways/admin-gateway`、运营数据库迁移和本记录。没有修改领域服务、部署文件、配置文件、商家助手、运营前端或运行中的业务容器。

## 计划与实现

验收条件：无显式录入即无可登录账号；密码和 TOTP 均在服务端验证；越权写入被拦截，角色变更/停用后旧令牌失效；关键变更发往实际 Kitex 服务，必填版本、金额及雪花 ID 不丢失；同请求号重复提交不得重复写；数据库中能看到成功、拒绝和待核实的审计。

| 范围 | 实现 |
|---|---|
| 身份和权限 | `POST /auth/sessions`、`POST /auth/sessions/refresh`、`DELETE /auth/sessions/current`、`GET /me`。Argon2id 密码、HMAC 动态口令（30 秒步长、±1 步、成功口令防重放）、同账号 5 次失败锁 15 分钟、来源 IP 每 15 分钟 30 次有效格式登录尝试。运营专用 Ed25519 签名，JWT 有效 10 分钟；刷新令牌族固定 24 小时，轮换且重放会吊销整族。会话及实时 RBAC 存 `admin_db`。引导账号管理角色及账号；这两个写权限不可转授。 |
| 系统和待办 | 账号列表、新建待录入、改角色、启停用；角色列表、新建、改权限；权限清单；`GET /system/audit-logs` 按操作员、操作关键词、时间分页。 `GET/POST /dashboard/todos` 和 `POST /dashboard/todos/{id}/complete` 保存运营手动待办及关闭人/时间。 |
| 商家 | `GET /merchants/applications/{id}?applicant_staff_id=…` 经 `GetCurrentApplication` 查已知申请并核对编号；`POST /merchants/applications/{id}/decision` 透传 `DecideApplication`，请求必须带 `version`，通过带正整数 ID 字符串 `commission_plan_id`、`category_ids`，驳回带 `reason`。`GET /merchants?account_id=…` 仅查询该商家账号关联店铺，`GET /merchants/{id}` 查询店铺资料；冻结/解冻调用 `GetShop` 和 `SetShopStatus`，原因留在运营审计。建店的事务、冻结事件及跨服务消费由领域负责。 |
| 商品 | `GET /products?shop_id=…` 按真实店铺查看商品；同范围的 `GET /products/audit-queue?shop_id=…` 仅查首次待审。对已审核商品的变更可调用 `GET /products/{id}/audit?shop_id=…` 查看待审版本。`POST /products/{id}/audit` 及 `POST /products/audit` 支持单个/批量通过驳回，待审修改必须透传 `revision_submitted_at_ms`（商品 ID → 查看时的提交毫秒）；保留逐项失败和串联审计。强制下架/恢复走 `TakedownProduct`、`RestoreProduct`。 |
| 营销 | `POST /campaigns/coupons` 实际创建平台券草稿，`POST /campaigns/coupons/{id}/activate` 单独发行；`GET /campaigns` 查本网关创建的券和营销 RPC 返回的未结束场次。展示标题由运营库保存；活动状态、领取量、库存取营销 RPC。已知报名编号可以审核。秒杀场次手动预热按 `ListFlashActivities` 查出的活动 SKU 编号发起；`GET …/warmup-status` 查展示状态，显式返回 `reconciled: false`。`POST /flash-sales/activities/{id}/reconcile` 才执行可能冻结活动的核对，单独校权和审计。 |
| 订单、售后和资金 | `GET /orders?order_no=…&buyer_id=…`、`GET /orders/{no}?buyer_id=…` 调用现有按买家归属查询的 RPC；不返回收货人、详细地址、买家备注。`GET /aftersale/arbitrations?shop_id=…` 查本店 `escalated` 售后单；`GET /finance/shops/{id}/accounts/{type}` 查商家待结算/可提现/冻结账户（不存在则为 404），`GET /finance/payments/{no}` 查真实支付单状态。 |
| 模型和消息 | `GET /ai/model-routes` 与 `GET /ai/model-metering?from=…&to=…` 读模型服务真实路由、计量；不把模型调用数显示为助手运行数。`GET /merchants/{id}/staff/{account}/messages/unread` 校验商家员工归属后读取 notify 未读数，范围为员工账号，不读消息正文，不将它当作 MQ 积压。 |

写入要求 RFC 4122 UUIDv7，兼容现有前端产生的 UUIDv4。运营审计保存请求号、主体、权限、目标及批量关联编号、操作摘要、来源 IP、结果和必要原因，不记认证凭据。运营库业务的成功写与审计完成同事务；跨服务写入先持久化审计登记再调用。确定结果同键重放；同键不同内容为 409；超时、断连、进程中断或跨库提交未确认时保留记录并返回结果待核实，相同键不会重新发起写入。先查询领域真值，再由值班人员处理，不能换键盲目重试。请求日志和审计记录用于关联；不得按天清理 `pending` 和 `unknown`，否则会丢失防重与核查线索。登录/刷新不缓存凭据响应，动态码和刷新轮换提供重放保护。

关键源码：[入口](../../../gateways/admin-gateway/main.go)、[认证](../../../gateways/admin-gateway/auth.go)、[HTTP / 审计](../../../gateways/admin-gateway/http.go)、[角色/待办](../../../gateways/admin-gateway/system.go)、[领域接入](../../../gateways/admin-gateway/domain.go)、[营销](../../../gateways/admin-gateway/marketing.go)、[迁移](../../../gateways/admin-gateway/migrations/0001_admin.up.sql)。

## 启用、配置和回滚

1. 独立 MySQL 8.4 `admin_db`，执行 `gateways/admin-gateway/migrations/0001_admin.up.sql`；运行用户只需该库的业务读写权限。无运行时建表或默认账号，启动检查迁移已落库。
2. 通过文件注入 `VC_ADMIN_MYSQL_DSN_FILE`、`VC_ADMIN_TOTP_KEY_FILE`（独立随机 32 字节，标准 Base64 编码）；服务还需 `VC_ADMIN_JWT_PRIVATE_FILE`（运营独立 Ed25519 私钥，PKCS#8 PEM）。多个实例应使用同一运营库及同一组运营密钥。密钥应限权保存，保留 TOTP 加密密钥的安全备份。
3. 迁移后一次性执行 `admin-gateway bootstrap`，另传 `VC_ADMIN_ENROLL_USERNAME`、`VC_ADMIN_ENROLL_NAME`、`VC_ADMIN_ENROLL_PASSWORD_FILE`、`VC_ADMIN_ENROLL_TOTP_FILE`。密码至少 16 个字符、拒绝常见初始密码与含用户名，建议用安全随机源生成；TOTP seed 由安全随机源生成，20–64 字节、无填充 Base32，认证器使用 SHA-1 / 6 位 / 30 秒。创建普通账号先用系统页面/API 写待录入账号，再以 `admin-gateway enroll` 录入对方凭据（无需 `…_NAME`），仅可激活待录入状态；HTTP 接口不下发密码或 TOTP seed。重复 bootstrap 被拒绝。保留日后丢失凭据时由数据库管理员锁定网关和恢复账号的手册，当前没有自助恢复接口。
4. HTTP 监听 `VC_ADMIN_HTTP_ADDR`（默认 `127.0.0.1:8017`，容器内可设 `:8017`）。同端口 `GET /healthz`：运营库连通返回 204，不通 503。反向代理后可设置 `VC_ADMIN_TRUSTED_PROXY_CIDRS`（逗号分隔，只填可信入口的实际地址段）；默认只认 TCP 来源地址。对外入口应提供 HTTPS。
5. 按 Compose 内的服务名/端口提供 `VC_MERCHANT_SERVICE_ADDR`、`VC_PRODUCT_SERVICE_ADDR`、`VC_MARKETING_SERVICE_ADDR`、`VC_ORDER_SERVICE_ADDR`、`VC_PAYMENT_SERVICE_ADDR`、`VC_AFTERSALE_SERVICE_ADDR`、`VC_SETTLEMENT_SERVICE_ADDR`、`VC_LLM_SERVICE_ADDR`、`VC_NOTIFY_SERVICE_ADDR`（见入口默认值）。不依赖 Redis 来保存运营会话。
6. 回滚先撤运营流量并停新网关，保留 `admin_db` 与密钥，已发生的业务审核或发行不会因停网关回滚。确需完全拆除时，先备份审计、账号、待办及活动显示名，再执行 `0001_admin.down.sql`；不能用删库代替业务补偿。

## 回归与证据

- 编译：`GOCACHE=/tmp/voyacart-gocache go build ./...` 及运营网关二进制构建。[编译原始日志与产物指纹](../../../eval/verification/2026-11-18-admin-gateway/build-f541c6e.log)。
- 单测、MySQL 和 Kitex 回归：`GOCACHE=/tmp/voyacart-gocache go test -race -v -count=1 -timeout=6m ./gateways/admin-gateway`，使用新起的临时 MySQL 8.4 与回环 Kitex 测试处理器，核对登录、RBAC、权限撤销、幂等、审计、写入不确定状态、雪花 ID、产品待审版本和秒杀 SKU 映射。[首轮失败原始日志](../../../eval/verification/2026-11-18-admin-gateway/mysql-kitex.log) 保留：Kitex 注册测试跑桩传了值类型；改用指针后[带竞态检测复测通过](../../../eval/verification/2026-11-18-admin-gateway/mysql-kitex-race.log)。最终补测编码路径下的幂等冲突和拆分后的账号/领域用例，见[最终回归](../../../eval/verification/2026-11-18-admin-gateway/regression-final.log)。[源码和迁移指纹](../../../eval/verification/2026-11-18-admin-gateway/source.sha256)。
- 真实外部链路：未接线上或现有 Compose 运行实例。经真实 Kitex 协议传输的测试处理器不等同于领域服务真实部署；未验证冻结事件在部署环境的最终可见性、买家实领券/核销、通道打款、MQ 运维、真实模型成本、真实业务效果。
- 效果验收：生产指标未知。未更改 Harness、模型路由策略、Prompt、计量算法或缓存，只读 LLM 服务的已有输出。

## 待协调的接口

| 能力 | 需要的领域接口或接线 |
|---|---|
| 商家审核队列 | merchant 缺按状态分页的 `ListApplications`、按申请号查资料的 `GetApplicationByID`、全平台店铺检索及佣金方案目录（现只接明确 ID）。前端审核表单须传申请 `version`、真实 `commission_plan_id` 和 `category_ids`。清退需领域原子核对履约及资金。 |
| 商品审核和管理 | product 缺平台管理列表、首次提交和修改版本统一分页队列、AI 预审结果与理由模板/分歧记录接口。现有 scoped 读接口不伪造风险等级；前端待接收 `shop_id` 和待审提交版本，不宜直接用原审查表 UI。类目运营写接口未接。 |
| 营销 | marketing 缺平台自动跨店满减（含试算、下单和平台补贴入账），缺全部平台券模板列表及全状态报名页、历史/按 ID 赛程；现 `ListFlashActivities` 只见 approved/active/frozen。秒杀每 SKU 数据为已有活动快照，一致性结论只能从审计 POST 获取。前端待增加券激活操作和部分成功/不确定结果展示。 |
| 订单、售后 | order 缺按单号直查、订单检索/手机号指纹/商家维度/日期检索、佣金与物流售后聚合详情；现有 GetOrder 按买家且排除已隐藏订单。aftersale 缺平台全局介入队列和正式裁决（全额/部分退款 Saga 与支持商家解冻），不能用通用 Close 绕过。 |
| 资金 | settlement/payment 缺结算批次、提现审核、通道对账和差异处理的运营业务接口；网关没有暴露通用账务转账、直接退款或模拟完成接口。 |
| 模型 / 运维 / 看板 | 缺 agent 运营聚合、脱敏回放、评测与变更接口；LLM 路由当前只读。MQ 消费组积压、死信及重放、任务和各服务 outbox、Prometheus 实时看板尚无管理数据接入，不返回演示数字。待办当前由运营人工维护，未自动汇总其他服务队列；风控与动态配置未接。 |
| 运营前端 | 登录、/me、退出请求形状可用；前端未持有/轮换刷新令牌，令牌到期需重登。员工新建弹窗需要从“初始密码”改为“待录入”；前端全平台页面仍需上表接口与字段接线。 |
