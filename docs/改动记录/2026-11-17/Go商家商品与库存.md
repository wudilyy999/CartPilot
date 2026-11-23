# Go 商家商品与库存

分支 `codex/go-catalog-merchant`（独立工作区），已变基到主线 `codex/go-platform` 的 `7ae79e3`，未推送。主线目前已到 `a2cc115`，本分支尚未再次变基。

## 需求

为商家后台补齐领域服务能力，对齐以下资料：

- `docs/platform/05-商家端接口.md` §1、§3、§4、§10；
- 前端合同 `web/packages/contracts/src/index.ts`；
- 模拟实现 `web/mock-server/src/routes/merchant.ts`。

具体要求：

1. merchant：
   - 员工用手机号加密码登录，连续失败后锁定，并返回所属店铺；
   - 按角色给出权限点，与 `web/apps/merchant/src/lib/permissions.ts` 和模拟 `/me` 一致；
   - 补齐店铺资料、退货地址、员工邀请 / 改角色 / 移除（M-SHOP-01..06）所需 RPC。
2. product：
   - 商家商品写入（M-PROD-01..06），所有写操作按 `shop_id` 校验归属；
   - 新增 outbox，接入 `vc_product`；
   - 提供运营审核、强制下架与恢复 RPC，供以后的运营网关调用。
3. inventory：
   - 商家库存（M-INV-01..04）；
   - 库存跌破预警阈值时同事务写 `stock.low`，回到阈值以上后才能再次触发；补货后写 `stock.restocked`；
   - 新增 outbox，接入 `vc_stock`。

原需求中的 merchant-gateway（`/api/merchant/v1` 全部 HTTP 路由）**不在本记录范围**，由主线另行实现；本分支没有网关代码。

## 具体变更

| 模块 | 概要 | 关键源码 | 提交 |
|---|---|---|---|
| merchant 迁移 | 员工登录锁定、入驻补充字段、店铺资料、运费模板名称、退货地址表 | `services/merchant/migrations/0003_staff_shop_settings.up.sql` | `0cc79b5` |
| merchant 登录与权限 | 登录锁定、所属店铺、实时角色与 22 个权限点 | `services/merchant/internal/service/staff.go` | `d92a670` |
| merchant 员工 | 邀请、改角色、移除，不能改或移除自己 | 同上 | `d92a670` |
| merchant 店铺设置 | 店铺资料、退货地址、运费模板列表与删除 | `services/merchant/internal/service/shop_settings.go` | `d92a670` |
| merchant 入驻 | 补充字段、申请人归属、version、提交前校验资料 | `services/merchant/internal/service/service.go`、`api/idl/merchant.thrift` | `d92a670` |
| merchant 进程 | PII 密钥配置，`MERCHANT_ADDR` 默认 `:8889` | `services/merchant/cmd/main.go` | `d92a670` |
| merchant 操作人 | `StaffAccess` 返回员工姓名 | `api/idl/merchant.thrift`、`staff.go` | `f975d19` |
| product 迁移 | outbox 三表；属性模板、驳回原因、运费模板引用、列表索引、待审版本、价格日志 | `services/product/migrations/0003_outbox.up.sql`、`0004_merchant_catalog.up.sql` | `f70420d` |
| product 商家写入 | 新服务 `ProductManageService`：列表、编辑、保存、提交审核、批量上下架、批量改价 | `services/product/internal/service/merchant.go`、`api/idl/product.thrift` | `f70420d` |
| product 运营 | 审核、强制下架、恢复 | 同上 | `f70420d` |
| product 进程 | etcd 发号、`StartOutbox("vc_product")`、注册第二个服务 | `services/product/cmd/main.go` | `f70420d` |
| inventory 迁移 | outbox；预警阈值与标记、已删除规格、流水操作人与原因 | `services/inventory/migrations/0005_outbox.up.sql`、`0006_merchant_stock.up.sql` | `5816243` |
| inventory 商家库存 | 店铺库存列表、手工调整、流水游标、预警阈值、规格同步 | `services/inventory/internal/service/merchant.go`、`api/idl/inventory.thrift` | `5816243` |
| inventory 预警与到货 | `stockSignals` 同事务写 `stock.low` / `stock.restocked` | 同上、`services/inventory/internal/service/service.go` | `5816243` |
| inventory 进程 | `StartOutbox("vc_stock")` | `services/inventory/cmd/main.go` | `5816243` |

### merchant

- **迁移 0003**：
  - `merchant_account` 增加姓名、手机号密文、失败次数、锁定截止、最近登录；
  - `merchant_application` 增加联系电话、店铺名、申请类目、执照图片、提交时间；
  - `shop` 增加简称、简介、待审核名称；
  - `shipping_template` 增加名称；
  - 新表 `return_address`。
- **登录**：
  - `Login` 按手机号内容指纹查账号。
  - 密码错误时在行锁内累加失败次数，第 5 次锁定 15 分钟（`ACCOUNT_LOCKED`），锁定期内正确密码也拒绝。
  - 账号不存在与密码错误都返回 `CREDENTIALS_INVALID`。
- **员工与权限查询**：
  - `GetStaff` 返回员工与所属店铺及角色。
  - `GetStaffAccess` 返回员工在店铺内的实时角色和 22 个权限点，顺序与模拟数据一致；不是本店员工返回 403 `PERMISSION_DENIED`。
  - 后续提交 `f975d19` 为它增加 `staff_name`，供调用方写价格日志与库存流水的操作人。
- **创建账号**：`CreateStaffAccount` 改为接收手机号明文与密码，由服务计算内容指纹、加密手机号、计算密码哈希。
- **员工管理**：
  - `InviteStaff` 按手机号邀请；账号不存在时创建无密码账号（设置密码前不能登录）；已在店铺返回 409；只能邀请 operator / service / finance。
  - `SetStaffRole` 不能改自己的角色（`CANNOT_CHANGE_SELF`）。
  - `RemoveStaff` 不能移除自己（`CANNOT_REMOVE_SELF`），账号本身保留。
  - 他店员工一律 `NOT_FOUND`。
- **店铺资料**：简介与 logo 立即生效；改名写入待审核名称，重名返回 `SHOP_NAME_TAKEN`。
- **退货地址**：
  - 第一个地址自动设为默认，设为默认时清除其他默认；
  - 默认地址不能删除（`DEFAULT_ADDRESS`）；
  - 每店最多 10 个（`LIMIT_REACHED`）；
  - 同店写入用店铺行锁串行化。
- **运费模板**：新增列表和按店铺删除；模板是否被商品引用，由调用方先向 product 的 `CountTemplateUsage` 查询。
- **入驻**：
  - 申请保存联系电话、店铺名、类目和执照图片；
  - `SaveApplication` 按申请人校验归属并检查 version；
  - `SubmitApplication` 请求改为 `{id, applicant_staff_id, version}`，资料不全时返回字段级 400；
  - 同一申请人只能有一份申请。
- **进程**：
  - 新增 `VC_PII_KEY_FILE`、`VC_PII_MAC_KEY_FILE`，取值为 32 字节原值或 64 位十六进制；
  - `MERCHANT_ADDR` 默认 `:8889`。

### product

- **迁移 0003**：`outbox`、`consumed_message`、`mq_dead_letter`。
- **迁移 0004**：
  - `category` 增加 `attribute_template`；
  - `spu` 增加驳回原因、运费模板引用，索引 `idx_shop(shop_id, status)` 换成 `idx_shop_status_updated(shop_id, status, updated_at)`；
  - 新表 `spu_draft`（在售商品的待审版本）、`price_change_log`。
- **服务注册**：新服务 `ProductManageService` 与 `ProductService` 在同一个 Kitex 进程注册。这样买家侧调用方和它们的测试替身不受影响。
- **商品列表**：`ListMerchantProducts` 按更新时间倒序分页，返回各状态计数和规格 ID。
- **编辑数据**：`GetProductEdit` 返回带 version 的编辑数据。
- **保存草稿 `SaveProduct`**：
  - 校验类目属性模板，必填项只在提交审核或修改在售商品时检查；
  - 规格组合按内容指纹唯一；
  - 价格 1 分到 100 万元，库存 0 到 999999，图片 1 到 9 张；
  - 更新时检查 version，不一致返回 `VERSION_MISMATCH` 并附带 `current_version`；审核中的商品返回 409；
  - 在售商品修改标题、类目或图片时写入待审版本，线上继续卖原版本。
- **提交审核**：`SubmitProduct` 把 draft / rejected 改为 auditing，同事务写 `product.audit_requested`。
- **批量上下架 `BatchShelve`**：
  - 一次不超过 200 个，逐条返回结果；
  - 上架要求商品已审核通过，且在调用方给出的“有库存”列表里；
  - 已是目标状态视为成功。
- **批量改价 `BatchPrice`**：一次不超过 500 条，每条单独事务；价格有变化时写变更日志并发布 `product.price_changed`。
- **规格查询与模板引用**：`ListMerchantSkus`、`CountTemplateUsage` 只返回本店数据。
- **运营接口**：
  - `AuditProducts`：1 到 50 件，每件单独事务，写 `product.audit_decided`；通过待审版本时覆盖线上内容；
  - `TakedownProduct`：写 `product.takedown`；
  - `RestoreProduct`：恢复上架。
- **归属**：他店商品一律 `NOT_FOUND`。
- **进程**：
  - 接入 etcd 发号和 `runtime.StartOutbox(..., "vc_product")`，注册第二个服务；
  - 主线把 `NewServer` 那一行改成了 `rpc.ServerOptions`，变基冲突时保留主线写法，本分支没有改这一行。

### inventory

- **迁移 0005**：新增 `outbox`（inventory 原本已有死信表）。编号从 0005 开始，避开主线秒杀占用的 0004。
- **迁移 0006**：
  - `sku_stock` 增加 `alert_threshold`（默认 10）、`low_alerted`、`retired`，以及 `idx_shop(shop_id, sku_id)`；上线时把已处于预警的规格标为“已提醒”；
  - `stock_ledger.biz_no` 放宽到 80 字符，增加操作人、原因，以及 `idx_sku_id(sku_id, id)`。
- **店铺库存列表 `ListShopStock`**：只含本店未删除的规格，支持 `low_only`，返回 `low_count`。
- **手工调整 `AdjustStock`**：
  - 在行锁内先查同业务号的流水；重复请求返回首次流水，并标 `duplicate=true`；
  - 条件更新 `available+delta>=0`；库存不足返回 422 `INVENTORY_INSUFFICIENT`，并附带 `available`；
  - 唯一键 `(biz_type, biz_no, sku_id)` 兜底。
- **流水 `ListLedger`**：按 id 倒序做游标分页。
- **预警阈值 `SetAlertThreshold`**：范围 0 到 99999，设置后按新阈值立即判断。
- **规格同步 `SyncSkus`**：商品保存后为新规格建库存行，并标记已删除的规格。
- **归属**：他店或已删除的规格一律 `NOT_FOUND`。
- **预警与到货 `stockSignals`**：
  - 在持有库存行锁的事务内判断；
  - 可售 ≤ 阈值且尚未提醒时，写 `stock.low` 并打上标记；回到阈值以上时清除标记；
  - 可售从 ≤ 0 变为正数时，写 `stock.restocked`；
  - 调用点：`writeLedger`（可售有变化时，覆盖预占、释放、秒杀划拨与归还）、手工调整、改阈值。
- **进程**：在消费者启动前接入 `runtime.StartOutbox(..., "vc_stock")`。

### 事件载荷

`docs/platform/10` 尚未同步这些载荷，见“未完成项”。所有 ID 都是字符串。

- `product.price_changed`：`spu_id`、`sku_id`、`old_price_cents`、`new_price_cents`
- `product.audit_requested`：`spu_id`、`shop_id`；在售商品的待审版本另加 `revision: true`
- `product.audit_decided`：`spu_id`、`shop_id`、`approved`、`reason`、`revision`
- `product.takedown`：`spu_id`、`shop_id`、`reason`
- `stock.low`：`sku_id`、`shop_id`、`available`、`alert_threshold`
- `stock.restocked`：`sku_id`、`shop_id`、`available`

## 验证方式与证据

所有测试都在本机 Docker 中进行：用 testcontainers 启动真实的 MySQL 和 Redis，运行 `go test -race -p 1 -count=1 -v`（`GOCACHE=/tmp/voyacart-gocache`）。

原始输出保存在 `eval/verification/2026-11-17-go-merchant/`，该目录被 git 忽略。各文件的内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-merchant/内容指纹-SHA256.txt)，用 `shasum -a 256` 生成。

| 阶段 | 代码版本 | 结果 | 原始输出 |
|---|---|---|---|
| merchant 迁移 0003 | `a3ae673`（变基前，对应 `0cc79b5`） | merchant 全包通过。当时测试还没覆盖新列，只能证明迁移可以执行 | [m0-merchant-migration-0003.txt](../../../eval/verification/2026-11-17-go-merchant/m0-merchant-migration-0003.txt) |
| merchant 服务 | `35cbc47`（变基前，对应 `d92a670`） | 18 个测试通过，新增 7 个，测试名见下文 | [m1-merchant.txt](../../../eval/verification/2026-11-17-go-merchant/m1-merchant.txt) |
| product 商家写入 | `5369d26`（变基前，对应 `f70420d`） | 11 个测试通过，新增 6 个，测试名见下文 | [m2-product.txt](../../../eval/verification/2026-11-17-go-merchant/m2-product.txt) |
| 变基到 `7ae79e3` 后复跑 | `f70420d` | product、merchant 全包通过 | [m2b-after-rebase-product-merchant.txt](../../../eval/verification/2026-11-17-go-merchant/m2b-after-rebase-product-merchant.txt) |
| inventory 商家库存 | `5816243` | 17 个测试通过，包括主线秒杀的 4 个；新增 6 个，测试名见下文 | [m3-inventory.txt](../../../eval/verification/2026-11-17-go-merchant/m3-inventory.txt) |
| merchant 操作人 | `f975d19` | merchant 18 个测试通过 | [m4a-merchant-staff-name.txt](../../../eval/verification/2026-11-17-go-merchant/m4a-merchant-staff-name.txt) |
| 收尾编译与静态检查 | `f975d19` | `go build ./...` 通过；`go vet` 检查 merchant、product、inventory 通过 | [m5-build-vet-services.txt](../../../eval/verification/2026-11-17-go-merchant/m5-build-vet-services.txt) |

新增测试：

- merchant：`TestLoginLockAndShops`、`TestStaffAccessPermissions`、`TestStaffInviteRoleRemove`、`TestShopProfileRename`、`TestReturnAddressRules`、`TestShippingTemplateOwnership`、`TestSubmitApplicationRequiresFields`
- product：`TestSaveProductValidationAndVersion`、`TestSubmitAndAudit`、`TestBatchShelve`、`TestBatchPrice`、`TestOnSaleRevision`、`TestTakedownSkusAndTemplateUsage`
- inventory：`TestListShopStockScopedAndLowOnly`、`TestAdjustStockOwnershipAndIdempotency`、`TestStockLowDedupAndRestocked`、`TestSetAlertThreshold`、`TestListLedgerCursor`、`TestSyncSkus`

新增测试覆盖的行为：

- **店铺归属**：员工、退货地址、运费模板、商品、规格、库存行、流水都不能跨店读写，他店数据一律返回 `NOT_FOUND`。商品列表和规格查询只返回本店数据。
- **乐观锁**：商品或入驻申请的 version 不一致时，返回 `VERSION_MISMATCH` 并附带当前版本。审核中的商品不能修改。
- **商品校验**：
  - 同一商品的规格组合重复时，返回字段级错误。
  - 价格越界、规格取值不完整、属性值不在可选范围内时，同样返回字段级错误。
- **批量逐条结果**：
  - 上下架逐条区分：他店商品、未审核、无库存、不在售、已是目标状态，并检查 200 条上限。
  - 改价逐条区分：他店规格、价格越界；价格没变时不写日志。
- **事件写入**：通过统计 outbox 行数，确认 `audit_requested`、`audit_decided`、`price_changed`、`takedown` 都和业务改动在同一事务里写入。
- **库存调整幂等**：同一业务号并发调用 6 次，只执行 1 次，其余返回首次流水。库存不足时拒绝，库存不变。
- **预警去重**：
  - 跌破阈值写一次 `stock.low`，继续下降不重复写。
  - 回到阈值以上后再跌破，会再写一次。
  - 从 0 补货写一次 `stock.restocked`，再次补货不重复写。
  - 调高阈值后立即重新判断。
- **登录锁定与权限**：第 5 次密码错误后锁定，锁定期内输入正确密码也被拒绝。权限点按角色给出，与模拟数据一致。

未验证：

- 真实 RocketMQ 投递，以及 notify、agent 对这些事件的消费。
- 跨进程 Kitex 调用：同一进程里两个 product 服务经 TTHeader 路由，以及业务错误回传。
- 网关层，以及与前端联调。
- 在主线最新提交 `a2cc115` 上复跑。

## 阶段失败与调整

- **merchant 首轮两个测试失败**：测试夹具里的入驻申请人不是真实账号，`GetStaffAccess` 关联账号表后查不到店主。改为先调用 `CreateStaffAccount` 再提交申请，业务代码和断言都没有放宽。这轮失败的原始输出没有单独保存，只保留了修复后的 m1。
- **product 三处调整**（都发生在 `5369d26` 提交之前，没有单独保存失败输出）：
  - Kitex 会给以 `Result` 结尾的结构体名加下划线，所以逐条结果结构体改名为 `BatchItem`。
  - `TestBatchShelve` 原先把“下架一件已在仓库的商品”预期为失败。按模拟实现，已是目标状态应视为成功，改正了测试预期。
  - 商家方法最初加在 `ProductService` 上，导致买家网关的测试替身编译失败，于是拆出独立的 `ProductManageService`。
- **变基冲突**：`services/product/cmd/main.go` 与主线“`NewServer` 改用 `rpc.ServerOptions`”的提交冲突，保留了主线写法。
- **inventory**：迁移编号顺延到 0005 开始，首轮测试即通过。
- **merchant-gateway 未完成**：开始编写网关代码时回复被拦截，没有生成任何网关文件。按协调结果改由主线另行实现，本分支不再继续。

## 启用与回滚

> 第1轮审阅修复新增了 inventory 迁移 0007 与消费组，并改了 0006 的回滚，见文末“第1轮启用与回滚”。

**启用顺序**：先执行迁移，再发布三个服务。迁移包括 merchant 0003、product 0003 和 0004、inventory 0005 和 0006。

**新增配置**：

- merchant：`VC_PII_KEY_FILE`、`VC_PII_MAC_KEY_FILE`。手机号内容指纹依赖 MAC 密钥，换了密钥后，已有账号无法再按手机号登录。
- product：`VC_ETCD_ENDPOINTS`，以及 outbox 投递用的 `VC_MQ_ENDPOINT`、`VC_MQ_TLS`。
- inventory：`VC_MQ_ENDPOINT`、`VC_MQ_TLS`。
- `MQ_ENDPOINT` 的默认值 `127.0.0.1:8081` 与买家网关探针端口相同，部署时必须显式设为 RocketMQ Proxy 地址。
- 主题 `vc_product`、`vc_stock` 已在 `deploy/compose/rocketmq/topics.sh` 中创建，无需另建。

**不兼容点**：

- merchant 有两个 RPC 的请求格式变了：`CreateStaffAccount` 从“内容指纹 + 密码哈希”改为“手机号 + 密码”；`SubmitApplication` 增加了申请人和 version。主线里这两个 RPC 在 merchant 服务之外没有调用方。
- 迁移前已有的员工账号没有手机号密文，`ListShopStaff`、`InviteStaff` 等读取员工列表的接口遇到这类账号会报错，需要重新创建账号或补写密文。主线基线中只有 `CreateStaffAccount` 会写账号表；线上是否已有这类账号，未知。
- product 进程启动时开始依赖 etcd 和 RocketMQ。

**回滚步骤**：

1. 先回退三个服务。
2. 再按逆序执行 down 迁移：inventory 0006 → 0005，product 0004 → 0003，merchant 0003。

**回滚注意**：

- inventory 0006 的 down 会把 `biz_no` 改回 32 字符。如果已有超过 32 字符的业务号（例如 `edit:` 加幂等键），down 会失败，需要先清理这些流水。
- down 会删除 outbox 中尚未投递的事件。
- product 0004 的 down 会恢复 `idx_shop(shop_id, status)` 索引。

## 未完成项

> 第1轮审阅修复之后的未完成项见文末“第1轮未完成项”。

- **merchant-gateway 由主线另行实现**。网关需要提供：
  - `/api/merchant/v1` 下的验证码、登录与选店令牌、`/me`、类目、入驻、商品、库存、店铺设置路由；
  - 按权限点拦截和幂等处理。

  网关还要负责这些跨服务步骤：
  - 保存商品后调用 inventory `SyncSkus`，再按差额调用 `AdjustStock`。这两次调用不是原子操作。
  - 上架前用 `ListMerchantSkus` 和 `ListShopStock` 汇总出有库存的商品。
  - 删除运费模板前调用 `CountTemplateUsage`。
  - 用 `staff_name` 作为操作人。
- **不在本次范围**：M-UP-01 上传预签名、商家刷新令牌。
- **文档未同步**：`docs/platform/05`、`09`、`10`、`11` 尚未按实现更新，包括新表与新列、事件载荷、端口与环境变量。当天 README 和总索引也还没有登记本记录。
- **事件消费**：agent 目前只消费 `price_changed`、`low`、`restocked`。`audit_requested`（商品预审）、`audit_decided`、`takedown` 还没有消费方。
- **店铺同步**：product 库的 `shop` 表与 merchant 店铺之间的同步（建店、改名、冻结）不在本分支。
- **前端合同差异**：inventory 流水类型 `flash_return` 在前端合同的 `StockLedgerEntry.biz_type` 里没有对应值。
- **复跑与审阅**：尚未变基到主线最新的 `a2cc115` 并复跑；本模块的只读审阅也还没做。

## 关联版本

- 基线：`codex/go-platform` 的 `7ae79e3`。
- 本分支提交：`0cc79b5`、`d92a670`、`f70420d`、`5816243`、`f975d19`，以及包含本记录的文档提交。
- 证据 m0、m1、m2 对应变基前的原提交：`a3ae673`、`35cbc47`、`5369d26`。

## 合入主线（2026-11-17）

- 以 cherry-pick 合入 `codex/go-platform`，无冲突：`db939aa`、`0d9d992`、`546f467`、`aa239e7`、`ac9aa30`（对应本分支 `0cc79b5`、`d92a670`、`f70420d`、`5816243`、`f975d19`），记录本身为 `8004a03` 的对应提交。合入时主线已含秒杀接线（`95e4150`），inventory 迁移编号 0005、0006 与主线不冲突。
- 合入后 `go build ./...`、三个服务 `go vet` 通过，`go test -race -p 1` merchant / product / inventory 全部通过：[postmerge-merchant-catalog.txt](../../../eval/verification/2026-11-17-go-merchant/postmerge-merchant-catalog.txt)。
- 商家网关在主线实现，见当日“Go 商家网关”记录。

## 审阅修复（第1轮）

审阅对象是本记录合入主线后的代码（基线 `1774f09`），共发现 5 个 P1 问题，在分支 `codex/fix-merchant-catalog` 上逐个修复。每个问题都先写能复现的测试，在修复前的代码（修复提交的父提交）上运行并保存失败输出，再修复并确认通过。修复前三个服务的测试全部通过：[baseline-before-fix.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/baseline-before-fix.txt)。下面的结论都来自单元与集成测试（testcontainers MySQL）。

### 1. 先下架再改内容可绕过审核（`b5cb7a9`）

- **问题**：只有 `on_sale` 商品修改标题、类目或图片才写待审版本（`spu_draft`），必填属性也只对 `on_sale` 校验。
- **触发条件**：商家先把商品下架到 `in_warehouse`，或者商品被运营强制下架为 `taken_down`。这时修改标题、类目、图片会直接写入线上，还能删掉必填属性；再上架或被恢复后，未经审核的内容直接在售。
- **修复**：`services/product/internal/service/merchant.go` 的 `SaveProduct` 把 `on_sale`、`in_warehouse`、`taken_down` 都当作已审核内容。修改标题、类目或图片时写 `spu_draft`（与在售商品同一路径），线上保留原版本；这三种状态保存时都校验必填属性。`draft`、`rejected` 保存时仍可暂缺必填属性，提交审核时再校验；`auditing` 不能修改。
- **测试**：`TestReviewedContentRevisionAfterUnshelve`，子测试 `in_warehouse`、`taken_down`。
- **修复前失败**（在 `1774f09` 上加入测试运行）：两个子测试都能删除必填属性，标题与图片直接写入线上，重新上架后线上是“未经审核的标题”：[p1-before.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p1-before.txt)。
- **修复后通过**：[p1-after.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p1-after.txt)。

### 2. 审核员通过的是没看过的待审内容（`daa75d1`）

- **问题**：`AuditProducts` 通过待审版本时，只按 `spu_id` 读取当时的 `spu_draft`。
- **触发条件**：审核员打开审核页后，商家再次保存，覆盖了待审版本。审核员点通过，线上换成了他没看过的标题、类目或图片。
- **修复**：
  - `api/idl/product.thrift` 的 `AuditProductsReq` 增加 `4: optional map<i64,i64> revision_submitted_at_ms`，即审核员看到的待审版本提交时间（毫秒），并重新生成 Kitex 代码。
  - 商品有待审版本时，如果请求没带该商品的提交时间，或与 `spu_draft.submitted_at` 不一致，该条返回 `ok=false`、`code=REVISION_CHANGED`，消息为“商家刚更新了待审内容，请刷新后重新审核”。这时不改任何数据，也不发 `product.audit_decided`。通过和驳回都按此处理；首次审核（`auditing`）不需要该字段。
  - 比较写在更新线上内容的 UPDATE 条件里（`d.submitted_at=?`），影响 0 行就判为已变化，读取与写入之间商家又覆盖也不会漏过。`submitted_at` 是 DATETIME(3)，按毫秒精确比较。
  - 商家覆盖待审版本时，`submitted_at` 取 `GREATEST(当前时间, 旧值 + 1 毫秒)`，同一毫秒内的两次覆盖也能区分。
- **测试**：新增 `TestAuditRevisionMustMatchSeenVersion`；`TestOnSaleRevision` 改为带提交时间审核。
- **修复前失败**（在 `b5cb7a9` 上先加入 IDL 字段与生成代码，服务逻辑不变，再加入测试运行）：带旧提交时间的通过请求返回成功，线上标题变成“审核员没看过的标题”：[p2-before.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p2-before.txt)。
- **修复后通过**：[p2-after.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p2-after.txt)。
- **不兼容点**：调用方不传新字段时，所有待审版本的审核都返回 `REVISION_CHANGED`。运营网关需要从 `GetProductEdit` 返回的 `pending_review.submitted_at_ms` 取值，按商品回传。目前仓库里 product 服务之外没有 `AuditProducts` 的调用方。

### 3. 并发登录可绕过 5 次失败锁定（`bc949e9`）

- **问题**：`services/merchant/internal/service/staff.go` 的 `Login` 在校验密码前不加锁地检查锁定状态，登录成功后又无条件清空 `locked_until`。失败事务虽然用了 `FOR UPDATE`，但不检查是否已锁定：达到 5 次锁定时计数清零，之后到达的失败又从 0 开始计数。
- **触发条件**：一批并发请求同时越过前置检查。某个请求刚触发锁定，同批里正确密码的请求会清除锁定，错误密码的请求会重新计数，整批得到的“账号或密码不正确”远多于 4 次，等于可以继续猜密码。
- **修复**：
  - 失败事务在 `SELECT … FOR UPDATE` 时同时读取 `locked_until > UTC_TIMESTAMP(3)`。已锁定就直接返回 `ACCOUNT_LOCKED`，不清零，也不计数。
  - 成功路径改为事务：先 `SELECT … FOR UPDATE` 复核锁定，已锁定返回 `ACCOUNT_LOCKED`；未锁定才执行 `failed_logins=0, locked_until=NULL, last_login_at=…`。
  - 前置的无锁检查保留，只用来让已锁定的账号尽早返回。
- **取舍**：审阅建议成功路径用带 `(locked_until IS NULL OR locked_until<=UTC_TIMESTAMP(3))` 条件的 UPDATE，影响 0 行就判为锁定。MySQL 驱动默认返回实际改动的行数（未开启 `clientFoundRows`），同一毫秒内两次成功登录时，第二次 UPDATE 不改变任何值，会被误判为锁定。所以改为在行锁内先查再写，锁定判断和清零仍在同一把行锁下完成。
- **测试**：
  - `TestLoginRacingLockout`：测试先持有账号行锁，让 `Login` 越过前置检查后在行锁上排队（用 `performance_schema.data_locks` 确认在等待），再提交锁定。子测试“正确密码”“错误密码”都应得到 `ACCOUNT_LOCKED`，锁定保持且失败计数为 0。
  - `TestLoginBurstCannotResetLockout`：12 个并发的错误密码请求，应恰好 4 次 `CREDENTIALS_INVALID`，其余为 `ACCOUNT_LOCKED`。
- **修复前失败**（在 `daa75d1` 上加入测试运行）：正确密码登录成功并清除了锁定；错误密码返回“账号或密码不正确”，计数重新变为 1；突发请求得到 10 次“账号或密码不正确”：[p3-before.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p3-before.txt)。
- **阶段失败**：第一版测试用 `information_schema.innodb_trx` 判断是否在等锁。这张表在连续读取间隔不足 0.1 秒时不刷新，“正确密码”子测试因此报“Login 没有在账号行上排队”，属于测试本身的无效失败，原样保留在 [p3-before-v1.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p3-before-v1.txt)。改用 `performance_schema.data_locks` 后，在修复前的代码上重新运行，得到上面的有效失败。
- **修复后通过**：[p3-after.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p3-after.txt)。

### 4. 新建、删除规格没有可靠地同步到库存（`58fa161`）

- **问题**：`SaveProduct` 新建或删除规格只写商品库。建立 `sku_stock` 行、标记已删除规格，都要靠调用方事后调用 inventory `SyncSkus`；既没有同事务 outbox，仓库里也没有调用方。
- **触发条件**：商家保存商品后，新规格没有库存行，无法调整库存；删除的规格在库存侧仍算在售。
- **修复**：
  - product：新增 `publishSkus`。`SaveProduct` 新建和更新时，都在同一事务内写 outbox 事件 `product.skus_changed`（主题 `vc_product`，标签 `skus_changed`）。载荷为 `shop_id`、`spu_id`、`version`（保存后的商品版本）、`items:[{sku_id, available}]`（保存后全部现存规格及初始库存）、`retired_sku_ids`（该商品全部已删除规格），ID 都是字符串。
  - inventory：从 `SyncSkus` 抽出 `syncSkus`，事件和 RPC 共用。缺少库存行的规格按初始库存建行，已有行不变，已删除规格标记 retired。新增消费组 `cg_inventory_product`，订阅 `vc_product` 的 `skus_changed`，接线在 `services/inventory/cmd/main.go`。
  - 消费时先校验载荷，不合法的直接转死信（`mq.ErrPermanent`）；再经 `outbox.Consume` 按事件 ID 去重；然后在 `spu_sku_sync` 的商品版本行锁内比较版本，不比已处理版本新的事件直接确认。这样，乱序晚到的旧快照不会给已删除的规格建出在售库存行。
  - 新迁移 `services/inventory/migrations/0007_product_sku_sync.up.sql`（带 down），新增 `consumed_message`（去重）和 `spu_sku_sync`（每个商品已处理的最大版本）两张表。
  - `deploy/compose/rocketmq/topics.sh` 增加消费组 `cg_inventory_product`。
- **取舍**：
  - `retired_sku_ids` 带上该商品的全部已删除规格，而不只是本次删除的，这样 inventory 跳过中间版本也不会漏删。代价是载荷随删除历史变长。
  - 每次保存都会发一条事件，规格没变也发；重复处理的结果相同。
- **测试**：
  - product `TestSaveProductPublishesSkusChanged`：新建、删除规格、重新添加规格共三次保存，每次一条事件，载荷与预期完全一致。
  - inventory `TestSkusChangedEvent`：消费后新规格建立库存行，已有库存不被覆盖；重复投递同一事件不报错，也不重置商家调整过的库存；v3 先到、v2 晚到时 v2 被忽略；另一个事件 ID 的旧 v1 快照晚到，既不复活已删除的规格，也不为快照中的旧规格新建库存行；不同商品分别记录版本；非法载荷转死信。
- **修复前失败**（在 `fe01efe` 上加入测试运行）：product 没有任何 `product.skus_changed` 事件；inventory 把该事件当作不支持的库存事件转死信：[p4-before.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p4-before.txt)。
- **修复后通过**：[p4-after.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p4-after.txt)。0007 的 down 与 up 往返用临时测试核对过，测试文件运行后已移除、没有提交：[p4-migration-0007-roundtrip.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p4-migration-0007-roundtrip.txt)。

### 5. 0006 回滚会因长业务号失败（`fe01efe`）

- **问题**：`services/inventory/migrations/0006_merchant_stock.down.sql` 把 `stock_ledger.biz_no` 从 VARCHAR(80) 缩回 VARCHAR(32)。
- **触发条件**：0006 之后写入了超过 32 字符的业务号，例如 36 字符的 UUID 幂等键，或 `edit:` 加幂等键。回滚时 ALTER 报数据过长，迁移停在脏状态。
- **修复**：down 保留 VARCHAR(80)，不再缩短，并加中文注释说明原因。放宽的长度对 0005 及更早的代码没有影响。
- **测试**：`TestMerchantStockDownKeepsLongBizNo`（新文件 `services/inventory/internal/service/migration_test.go`）。依次执行 0001 到 0006 的 up，写入 `edit:` 加 UUID 的流水；执行 0006 down 后业务号原样保留，再执行 0006 up 也能成功。
- **修复前失败**（在 `bc949e9` 上加入测试运行）：执行 down 报 `Error 1406 (22001): Data too long for column 'biz_no'`：[p5-before.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p5-before.txt)。
- **修复后通过**：[p5-after.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/p5-after.txt)。

### 第1轮最终验证

- 代码版本 `58fa161`：`go build ./...` 通过，三个服务的 `go vet` 通过，`go test -race -p 1 ./services/product/... ./services/merchant/... ./services/inventory/...` 全部通过：[final-build-vet-test.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/final-build-vet-test.txt)。
- 文档提交另外修改了 `api/idl/product.thrift` 的两处注释，把“在售商品”改为“已审核商品（在售、在库、被下架）”。重新生成的 Kitex 代码没有变化，`go build ./...` 通过，没有重跑测试：[doc-idl-comment-build.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/doc-idl-comment-build.txt)。
- Harness 影响检查：本轮改动的文件不涉及 Harness（`harness_changed: false`），不需要运行 `make eval-harness`：[harness-impact.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/harness-impact.txt)。
- 证据文件的内容指纹：[内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-merchant-fix1/内容指纹-SHA256.txt)。
- 真实 RocketMQ 投递、跨进程 Kitex 调用和网关联调都没有验证。

### 第1轮启用与回滚

**启用顺序**：

1. 执行 inventory 迁移 0007，再运行 `deploy/compose/rocketmq/topics.sh` 创建消费组 `cg_inventory_product`。主题 `vc_product` 已经存在。
2. 发布 inventory，让消费者先就位。
3. 发布运营网关，审核待审版本时回传 `revision_submitted_at_ms`。旧版 product 会忽略这个可选字段。
4. 发布 product，之后每次保存商品都会发布 `product.skus_changed`。
5. 发布 merchant。本轮 merchant 没有迁移，也没有配置变化。

**存量数据**：已有商品不会补发事件，库存行仍要按原方式（调用 `SyncSkus`）建立。`spu_sku_sync` 从空表开始，每个商品的第一条事件都会被应用。

**回滚**：

- 按启用的逆序回退服务。product 回退后不再发布事件；运营网关多传的可选字段对旧服务无影响。
- inventory 0007 的 down 会删除 `consumed_message` 和 `spu_sku_sync`，去重与版本记录随之丢失；再次升级后版本从头记录。
- 0006 的 down 不再缩短 `biz_no`，上文“回滚注意”里“需要先清理长业务号”的说明不再适用。
- product 与 merchant 本轮没有迁移。

### 第1轮未完成项

- **运营网关**不在本分支，需要从 `GetProductEdit` 的 `pending_review.submitted_at_ms` 取值，调用 `AuditProducts` 时按商品回传；不传时，待审版本的审核都会返回 `REVISION_CHANGED`。
- **商家网关**：主线网关如果在保存商品后调用 `SyncSkus`，应改为依赖事件。`SyncSkus` 不比较版本，调用延迟到达时，可能给已删除的规格建出在售库存行。
- **库存行异步建立**：保存商品后立刻调整新规格的库存，可能因库存行还没建立而得到 NOT_FOUND，网关需要提示商家稍后再试或自行重试。
- **存量商品**没有补发 `product.skus_changed`。
- **平台文档**：`docs/platform/05`（M-PROD-03 仍只写“已上架商品”）、`06`（A-PROD-02 的新字段）、`09`（`spu_sku_sync`、inventory 的 `consumed_message`）尚未同步；本轮只更新了 `docs/platform/10` 的事件说明。
- **外部链路与合入**：真实 RocketMQ 投递、跨进程 Kitex 调用没有验证；本分支尚未合入 `codex/go-platform`，也没有在主线最新提交上复跑。

### 第1轮关联版本

- 基线：`1774f09`。
- 修复提交：`b5cb7a9`（问题 1）、`daa75d1`（问题 2）、`bc949e9`（问题 3）、`fe01efe`（问题 5）、`58fa161`（问题 4），以及包含本节的文档提交。


## 审阅修复（完整重审）

### 需求

对合入主线后的商家服务（基线 `4fc8ff0`）做了一次完整重审，发现 6 个 P1 问题，在分支 `codex/fix-merchant-rr` 上逐个修复：

1. 店铺冻结或清退后员工权限不变，product 的上架、改价和 settlement 的提现也不检查店铺状态。
2. 店主之间可以互相降级或移除，两名店主同时移除对方会让店铺无主；改角色时，目标若被并发移除，会越界崩溃。
3. 邀请时新建的员工账号没有密码，也没有任何接口能设置密码，新员工永远无法登录。
4. 审核通过与建店分两次调用。中间失败时，申请会停在 approved、shop_id=0，并永久占用信用代码。
5. 保存商品只检查运费模板 id 大于 0，可以引用他店或已删除的模板；“先统计、再删除”也不是原子操作。
6. 已审核商品修改副标题、品牌、详情、属性、规格名称与取值后直接上线，与 05 M-PROD-03“只有价格和库存不需审核”不符。

每个问题的处理流程相同：先写复现测试，在修复前的代码（修复提交的父提交）上运行并保存失败输出；再修复，确认测试通过后单独提交。下文结论都来自单元与集成测试，测试环境是 testcontainers MySQL 8.4，隔离级别为 `READ-COMMITTED`。

**日期说明**：这一轮从 2026-11-17 晚开始，跨过零点，到 2026-11-18 凌晨完成；问题 5、6、最终验证和文档都在 11-18 完成。按任务要求，记录追加在 11-17 的本文件，证据也放在 `eval/verification/2026-11-17-go-merchant-rr/`，没有按“跨天建当天记录”另建 11-18 记录。各证据文件里都记有实际运行时间。

### 1. 冻结、清退店铺的员工权限与写操作（`de701f3`）

- **问题**：
  - `services/merchant/internal/service/staff.go` 中的 `GetStaffAccess` 不看店铺状态：冻结店铺的店主仍有全部 22 个权限，清退店铺的员工也能进入。
  - product 的新建与修改商品、提交审核、改价、上架，以及 settlement 的 `Withdraw`，都不检查店铺状态。
- **修复**：
  - **merchant**：
    - 店铺冻结时只保留查看类权限（`*.view`），以及订单、售后履约权限：`orders.ship`、`orders.reveal`、`orders.export`、`aftersale.decide`。
    - 店铺清退时返回 403 `SHOP_TERMINATED`“店铺已清退，无法进入”。
    - 响应里的 `shop.status` 供网关提示。
  - **product**：
    - 本库原本已有 `shop` 表，买家侧查询也按 `shop.status='active'` 过滤，但没有任何逻辑更新这个字段。
    - 新增 `HandleEvent`：消费组 `cg_product` 订阅 `vc_merchant` 的 `frozen || unfrozen`，并据此更新 `shop.status`。
    - `SaveProduct`、`SubmitProduct`、`BatchPrice` 以及 `BatchShelve` 的上架操作都先检查店铺状态，非 active 时返回 422 `SHOP_FROZEN`“店铺已被冻结，暂时无法管理”。下架不受限制。
  - **settlement**：
    - 新增迁移 `0005_shop_status`（含 down）。
    - 原消费组 `cg_settlement` 的 `vc_merchant` 订阅从 `approved` 扩展为 `approved || frozen || unfrozen`，冻结与解冻事件写入 `shop_status`。
    - `Withdraw` 先按幂等键返回已有提现单，再在事务内用 `FOR SHARE` 读取店铺状态；店铺冻结时返回 `SHOP_FROZEN`“店铺已被冻结，暂不能提现”。
- **取舍**：
  - 06 A-MER-04 只写了“进行中的订单与售后正常履约”，因此按以下原则裁剪：
    - `orders.export` 是只读导出，保留。
    - `reviews.reply` 不属于订单与售后履约，去掉。
    - `assistant.use` 可能代为执行写操作，去掉。
  - settlement 的店铺状态有两个获取方案，选择了消费事件：`vc_merchant` 是按 `shop_id` 分区的顺序主题，消费结果保存在本库，不依赖网关每次调用前都记得检查。
  - 如果 product 本库没有该店铺行，检查会放行，事件也直接确认。这种情况只能由网关按裁剪后的权限拦截。
- **测试**：
  - merchant：`TestStaffAccessByShopStatus`。
  - product：`TestFrozenShopRejectsWrites`，覆盖冻结事件、解冻事件，以及冻结时仍可下架。
  - settlement：`TestFrozenShopCannotWithdraw`。
- **修复前失败**（在 `4fc8ff0` 上只加入测试）：
  - 冻结店铺的店主拿到全部 22 个权限；清退店铺员工的权限请求返回成功。
  - 冻结后，新建商品、修改商品、改价和上架都成功。
  - settlement 把 `merchant.frozen` 当作不支持的事件，转入死信。
  - 原始输出：[p1-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p1-before.txt)。
- **修复后通过**：merchant、product、settlement 全包通过：[p1-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p1-after.txt)。

### 2. 店主保护，以及改角色、移除员工的并发（`2411c3c`）

- **问题**：
  - `SetStaffRole` 读出 `current` 后没有使用。
  - 店主能把另一名店主降级或移除；两名店主同时移除对方后，店铺就没有店主了。
  - 读取和更新不在同一事务。目标员工在两步之间被移除时，`items[0]` 会越界崩溃。
  - `AddShopStaff` 能直接添加店主。
- **修复**：
  - 新增 `lockStaffPair`：在同一事务内，用 `SELECT … FOR UPDATE` 同时锁定操作人和目标两行，并按 `account_id` 升序加锁，避免互相等待造成死锁。
  - 在锁内完成以下检查：
    - 复核操作人仍是本店店主，否则返回 403 `PERMISSION_DENIED`“只有店主可以管理员工”。
    - 目标不存在时返回 `NOT_FOUND`。
    - 目标是店主时返回 422：改角色为 `CANNOT_CHANGE_OWNER`，移除为 `CANNOT_REMOVE_OWNER`。
  - 改角色后，在同一事务内读取结果。
  - `AddShopStaff` 与邀请使用同一套角色校验，不能添加店主。店主只在建店时产生。
- **测试**：
  - 新增 `TestStaffOwnerProtection`、`TestSetStaffRoleRacingRemove`。
  - `TestShopStatusAndStaff` 中的“添加 owner”改为“添加 operator”。
- **修复前失败**（在 `de701f3` 上只加入测试）：
  - 能添加第二名店主，也能把另一名店主降级。
  - 两名店主并发移除对方都成功，店主数变为 0。
  - 非店主也能移除员工。
  - 改角色与移除员工并发时出现 `index out of range [0] with length 0`。
  - 原始输出：[p2-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p2-before.txt)。
- **修复后通过**：[p2-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p2-after.txt)。

### 3. 被邀请员工无法设置密码（`c2a9b3f`）

- **问题**：`InviteStaff` 为新手机号创建的账号 `password_hash` 为空，IDL 中也没有设置密码的方法，新员工永远无法登录。
- **修复**：
  - **迁移**：新增 merchant 迁移 `0004_staff_activation`（含 down），为 `merchant_account` 增加 `activation_digest`、`activation_expires_at` 两列。
  - **邀请**：账号还没有设置密码时，生成一次性激活码。
    - 明文只在本次响应的 `ShopStaff.activation_code`（IDL 字段 8）中出现一次，库里只存内容指纹。
    - 有效期 72 小时。
    - 激活码由网关或通知服务发送给员工。
  - **激活接口**：新增 `ActivateStaff{phone, code, password}`。
    - 密码至少 8 位。
    - 在事务内锁定账号行，按常数时间比较激活码，并检查有效期。
    - 成功后设置密码、清空激活字段，同时清除登录失败计数和锁定：持有激活码的人已经重新设置了密码，旧的失败记录不再有意义。
    - 激活码错误、过期、已使用，或手机号未知，一律返回 422 `ACTIVATION_INVALID`“激活码不正确或已过期”，不透露手机号是否存在。
  - **重复邀请**：
    - 账号未激活、已在本店：按本次邀请更新角色，并生成新码，旧码作废。
    - 账号已激活、已在本店：返回 `CONFLICT`。
    - 已激活账号加入新店铺：不发激活码。
- **测试**：
  - 新增 `TestStaffActivation`、`TestStaffActivationMigrationDown`。
  - `TestStaffInviteRoleRemove` 按新的重复邀请规则调整。
- **修复前失败**（在 `2411c3c` 上只加入测试）：
  - 修复前没有激活接口和激活码字段，测试在编译阶段失败。
  - 另附静态检查：修复前只有 `CreateStaffAccount` 会写入非空密码。见 [p3-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p3-before.txt)。
  - 这条修复前证据是编译失败，不是运行时断言失败。
- **修复后通过**：[p3-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p3-after.txt)。

### 4. 审核通过与建店在同一事务完成（`18b8ad7`）

- **问题**：`DecideApplication` 审核通过后，还要由调用方另传店名，再调用 `CreateShop`。如果建店失败，或网关在两步之间失败，申请会停在 approved、shop_id=0，信用代码也会被一直占用。
- **修复**：
  - `DecideApplication` 在事务内用 `FOR UPDATE` 读取申请：
    - 申请不存在时返回 `NOT_FOUND`。
    - 状态或 version 不一致时返回冲突。
  - 审核通过时，在同一事务内写入以下内容：
    - 店铺，店名取申请里的 `shop_name`；店名为空时返回 `SHOP_NAME_REQUIRED`。
    - 店主关系。
    - 经营类目。
    - 默认运费模板。
    - `merchant.approved` outbox。
  - 店名触发 `uk_name` 冲突时整体回滚并返回 `SHOP_NAME_EXISTS`。申请保持 `pending_review`，运营可以驳回，让商家改名。
  - 删除 `CreateShop` 和 `CreateShopReq`，并重新生成 Kitex 代码。仓库里只有测试调用过 `CreateShop`，相关测试已一并修改；网关不在本仓库。
  - 旧数据采用启动检查的方式处理：
    - 新增 `CheckLegacyData`，查找状态为 approved 但没有店铺的申请。
    - `services/merchant/cmd/main.go` 启动时调用该检查。发现这类申请时，记录带申请 id 的错误并退出。
    - 处理方法：先把这些申请改回 `pending_review`，再由运营重新审核。
- **测试**：
  - 新增 `TestApproveCreatesShopInSameTx`、`TestCheckLegacyApprovedWithoutShop`。
  - `TestCreateShopIdempotentAndOutbox` 改为 `TestApproveOnceAndOutbox`。
  - `TestDecideApplicationRejectAndCreateShop` 改为 `TestDecideApplicationRejectAndApprove`。
  - 删除 `TestCreateShopNameConflict`，这个场景由 `TestApproveCreatesShopInSameTx` 覆盖。
- **修复前失败**（在 `c2a9b3f` 上只加入测试）：
  - 审核通过后 `shop_id=0`，也没有店铺、店主、类目、运费模板和 `merchant.approved`。
  - 同名申请同样审核通过，之后停在 approved，无法驳回。
  - 原始输出：[p4-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p4-before.txt)。
- **修复后通过**：merchant 26 个测试通过：[p4-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p4-after.txt)。

### 5. 运费模板归属，以及“被引用不可删”（`d3b79e9`）

- **问题**：
  - `SaveProduct` 只检查 `shipping_template_id>0`，可以引用他店模板或已删除的模板。
  - `CountTemplateUsage` 只按店铺统计。
  - 网关“先统计、再删除”不是原子操作。
- **方案**：模板本体在 merchant 库，product 无法跨库加锁。因此在 product 本地登记模板引用，让“保存商品”和“删除前退役”锁住同一行。
  - **新增迁移 `0005_shipping_template_ref`（含 down）**：
    - 新表 `shipping_template_ref(id, shop_id, retired_at)`。
    - 按已有商品回填。
    - 为 `spu` 增加 `idx_shipping_template`。
  - **`SaveProduct`**：新建和更新都在事务内处理模板引用。更新时，先完成商品归属、版本和内容校验，再执行以下步骤：
    1. 用 `INSERT IGNORE` 登记模板；模板第一次被引用时，按本次 `shop_id` 登记归属。
    2. 用 `FOR SHARE` 读取这一行。
    3. 模板不属于本店或已退役时，返回字段错误 `shipping_template_id`：“运费模板不存在或已删除”。
  - **新增 `RetireShippingTemplate{shop_id, id}`**：在同一个事务内执行以下步骤：
    1. 登记模板，并直接对该行加排他锁。
    2. 他店模板返回 `NOT_FOUND`。
    3. 统计所有引用该模板的商品，不按店铺过滤。这样，修复前留下的跨店引用也会阻止删除。
    4. 有引用时返回 409 `TEMPLATE_IN_USE`：“有 N 件商品正在使用这个模板，不能删除”，并附带 `used_by`，与 mock 一致。
    5. 没有引用时标记为退役；已经退役时，重复调用直接成功。
  - **网关删除模板**：先调用 `RetireShippingTemplate`，成功后再调用 merchant `DeleteShippingTemplate`。
  - **`CountTemplateUsage`**：改为统计登记在本店名下模板的全部引用，只用于列表展示。
- **为什么没有竞态窗口**：保存和退役锁住的都是 `shipping_template_ref` 中的同一行。
  - 保存先拿到共享锁：退役必须等保存提交后才能拿到排他锁，之后的计数会包含这次保存。
  - 退役先拿到锁：保存会在 `INSERT IGNORE` 或 `FOR SHARE` 处等待；退役提交后，保存读到模板已退役，于是被拒绝。
  - 测试库和生产库都使用 `READ-COMMITTED`。加锁读，以及拿到锁之后的普通读，都能读到对方已提交的数据。
- **仍有的窗口**：
  - 模板第一次被引用时，product 信任网关传入的 `shop_id` 来登记归属。网关仍需先向 merchant 校验模板归属，退役前也一样。
  - 网关退役成功后，如果 merchant 删除失败，模板会先在 product 中变为不可用。这个失败方向是安全的，而且重试是幂等的。
  - 绕过退役、直接删除模板的旧网关仍然无法拦住。
- **测试**：
  - 新增 `TestShippingTemplateMustBelongToShop`、`TestRetireShippingTemplate`、`TestRetireShippingTemplateRacingSave`、`TestShippingTemplateRefMigrationDown`。
  - 并发测试覆盖两个方向：一个事务先持有锁，另一方必须等待至少 500 毫秒，不能直接返回。
- **修复前失败**（在 `18b8ad7` 上只加入第一个测试）：
  - 店铺 10 新建商品、修改已有商品时，都能引用店铺 20 的模板 77。
  - `CountTemplateUsage` 统计到 1 件，库里实际有 3 件。
  - 原始输出：[p5-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p5-before.txt)。
- **修复后通过**：product 全包通过：[p5-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p5-after.txt)。

### 6. 已审核商品的内容修改进入待审版本（`334c294`）

- **问题**：已审核商品修改标题、类目或图片时会写入待审版本；但品牌、副标题、详情、属性，以及商家自定义的规格名称和取值，保存后会直接写入线上。
- **修复**：沿用第 1 轮的待审版本（`spu_draft`）和 `revision_submitted_at_ms` 核对机制。
  - **新增迁移 `0006_spu_draft_content`（含 down）**：
    - `spu_draft` 增加六列：`brand`、`subtitle`、`description`、`attributes`、`spec_dims`、`sku_specs`。
    - 新列允许 NULL，用来表示迁移前生成的旧待审版本：读取时用线上值补齐；审核通过时只替换标题、类目和图片，其余内容和规格不变。
  - **`SaveProduct`**：对已审核商品（在售、在库、被下架）读取线上内容，并逐项比较。
    - 比较范围：标题、类目、图片、品牌、副标题、详情、属性、规格维度，以及保留规格的取值。
    - 属性按名称比较，因为保存时会重新排序。
    - 规格维度按序列化结果比较，因此维度和取值的顺序变化也需要审核。
  - **写入待审版本**：任一项发生变化时，整份内容写入待审版本；线上的 `spu`、`spu_detail`，以及保留规格的取值和组合指纹，都写回原值。
  - **立即生效**：价格（仍写价格变更日志）、库存、编码、运费模板，以及删除规格。
  - **待审期间不能新增规格**：规格名称或取值待审时，同一次保存新增规格会返回字段错误 `skus.N.spec`：“规格名称或取值修改待审核，审核通过后再新增规格”。新规格的取值也需要先审核。
  - **`AuditProducts` 审核通过**：
    1. 在锁内按毫秒核对 `submitted_at`；不一致时仍返回 `REVISION_CHANGED`。
    2. 按待审维度重算现存规格：待审版本中有的规格改为待审取值；待审期间按线上维度新增的规格保留原取值；然后重算组合指纹。
    3. 有规格不符合待审维度，或组合重复时，该条返回 `SPEC_CONFLICT`，不修改任何数据，审核员可以驳回。
    4. 先把指纹改成临时值再写入，避免规格互换取值时撞唯一索引；然后整体覆盖线上内容。
  - **`specDigest`**：从原有逻辑中抽出组合指纹计算，供保存校验和审核通过共用，保证两边算法一致。
  - **IDL**：`PendingRevision` 增加 5–10 号可选字段，分别是品牌、副标题、详情、属性、规格维度，以及规格 id 到待审取值的映射；已重新生成 Kitex 代码。
- **测试**：
  - `TestReviewedContentFieldsGoToRevision`：6 个子测试，分别修改副标题、品牌、详情、属性、规格取值和规格名称。
  - `TestRevisionCarriesAndAppliesContent`：验证待审内容完整、价格立即生效、待审期间新增规格被拒，以及审核通过后整体上线、指纹已重算。
  - `TestRevisionSpecConflict`：规格冲突返回 `SPEC_CONFLICT`，线上内容不变，之后可以驳回。
  - `TestLegacyRevisionWithoutContent`：旧待审版本。
  - `TestSpuDraftContentMigrationDown`：迁移 down/up 往返。
- **修复前失败**（在 `d3b79e9` 上只加入第一个测试）：6 个子测试都没有生成待审版本，线上的副标题、品牌、详情、属性、规格维度和规格取值都被直接修改：[p6-before.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p6-before.txt)。
- **修复后通过**：product 24 个顶层测试通过：[p6-after.txt](../../../eval/verification/2026-11-17-go-merchant-rr/p6-after.txt)。
- **对已有测试的影响**：`TestReviewedContentRevisionAfterUnshelve` 把属性改为“材质：金属”，现在这项修改也会进入待审版本，原有断言仍然成立。

### 完整重审最终验证

- **代码版本**：`334c294`。运行时，工作区只有 `docs/platform` 的文档改动。
  - `go build ./...` 通过。
  - merchant、product、settlement、inventory 的 `go vet` 通过。
  - 四个包逐个运行 `go test -race -p 1 -count=1 -v`，全部通过：merchant 26 个、product 24 个、settlement 19 个、inventory 19 个顶层测试。
  - 原始输出：[final-build-vet-test.txt](../../../eval/verification/2026-11-17-go-merchant-rr/final-build-vet-test.txt)。
- **Harness 影响检查**：改动文件不涉及 Harness（`harness_changed: false`），不需要运行 `make eval-harness`：[harness-impact.txt](../../../eval/verification/2026-11-17-go-merchant-rr/harness-impact.txt)。
  - 第一次用系统 Python 运行时，缺少 `agentscope` 模块，没有得到结果。原始输出保留在 [harness-impact-v1-system-python.txt](../../../eval/verification/2026-11-17-go-merchant-rr/harness-impact-v1-system-python.txt)。
  - 之后改用主仓库已安装依赖的虚拟环境解释器，在本 worktree 中重跑。
- **证据指纹**：证据文件的内容指纹见 [内容指纹-SHA256.txt](../../../eval/verification/2026-11-17-go-merchant-rr/内容指纹-SHA256.txt)，逐个文件计算，不含该清单自身。证据目录被 git 忽略，只保存在本机。
- **未验证**：
  - 真实 RocketMQ 投递，包括 `cg_product`、`cg_settlement` 收到冻结事件。
  - 跨进程 Kitex 调用。
  - 网关与前端联调。
  - 在主线最新提交上复跑。

### 完整重审阶段失败与调整

- **问题 3 的修复前证据是编译失败**：修复前没有激活接口，测试无法编译。这只能证明接口缺失，不能证明运行时行为。因此另附静态检查，说明修复前只有 `CreateStaffAccount` 会写入非空密码。
- **问题 5 的第一版测试无效**：第一版测试修改的是在售商品 101。在售商品要求必填属性，修复前得到的是属性字段错误，不是模板错误。该次运行输出被第二次运行覆盖，没有保留。改为修改本店新建的草稿后，在修复前代码上得到有效失败。
- **问题 6 的第一次代码替换没有生效**：替换脚本中的转义字符写错，第一个断言没有命中，脚本直接中止，没有写入任何代码。同一条命令里的 Kitex 生成没有产生变化。修正脚本后重新执行。
- **环境中断**：修复问题 6 期间，机器磁盘写满，Docker Desktop 停止。暂停期间只改代码，没有运行需要 Docker 的测试，因此没有出现因环境导致的测试失败输出。Docker 恢复后，按原流程运行测试。
- **Harness 影响检查第一次失败**：见上文，属于环境问题，换用解释器后重跑。

### 完整重审启用与回滚

**启用前的数据检查**：

1. **merchant**：查出状态为 approved、但没有店铺的申请，先改回 `pending_review`，再由运营重新审核。否则新版 merchant 会拒绝启动，错误信息里会带申请 id。
2. **product**：迁移 0005 回填时，每个模板取最小的 `shop_id` 作为归属。上线前用下面的语句确认，没有模板被多个店铺的商品同时引用：

   `SELECT shipping_template_id FROM spu WHERE shipping_template_id>0 GROUP BY shipping_template_id HAVING COUNT(DISTINCT shop_id)>1`

   有结果时，先核对这些模板的实际归属，再上线。
3. **product 店铺数据**：本库 `shop` 表没有从 merchant 同步店铺数据。新店不在本库时，冻结检查会放行，冻结事件也会直接确认。

**启用顺序**：

1. 执行迁移：merchant 0004、product 0005 与 0006、settlement 0005。这些迁移都只新增表、列或索引，旧代码可以照常运行。
2. 运行 `deploy/compose/rocketmq/topics.sh`。`cg_product` 和 `cg_settlement` 已在消费组列表中，不需要修改脚本。
3. 先发布 settlement 和 product，让 `frozen / unfrozen` 的消费者先就位。product 发布后，已审核商品的内容修改都会进入待审版本。
4. 发布 merchant。
5. 网关与前端需要同步适配：
   - **运营网关**：审核入驻申请时，不再调用 `CreateShop`，也不再另传店名。
   - **商家网关**：新增激活路由，调用 `ActivateStaff`；把邀请响应里的 `activation_code` 交给通知服务发送。
   - **删除运费模板**：先调用 `RetireShippingTemplate`，成功后再删除。
   - **新错误码**：`SHOP_FROZEN`、`SHOP_TERMINATED`、`CANNOT_CHANGE_OWNER`、`CANNOT_REMOVE_OWNER`、`ACTIVATION_INVALID`、`SHOP_NAME_EXISTS`、`TEMPLATE_IN_USE`、`SPEC_CONFLICT`。
   - **运营审核页**：展示待审版本的 5–10 号字段。

**回滚**：

- **服务回退**：按启用的逆序回退，注意以下几点：
  - 旧版 merchant 依赖 `CreateShop`，网关需要同时回到旧的调用方式。
  - 迁移 0006 之后生成的新待审版本，旧版 product 只会应用其中的标题、类目和图片，其余内容会丢失。回退前应先审核掉这些待审版本。
  - 已退役的模板会留在 `shipping_template_ref` 中，旧代码不会读取。
- **迁移 down**：
  - **merchant 0004**：删除激活相关的两列，尚未使用的激活码随之失效。
  - **product 0005**：删除模板登记表和 `spu` 上的索引，退役记录随之丢失。
  - **product 0006**：删除待审版本新增的六列，待审中的规格与内容修改随之丢失。
  - **settlement 0005**：删除 `shop_status`，冻结状态随之丢失。在再次升级并重新收到事件之前，冻结店铺仍可提现。
- 0005 和 0006 的 down/up 往返都有测试覆盖。

### 完整重审未完成项

- **网关**：不在本仓库，尚未适配，需要处理上节第 5 步列出的全部变化。网关适配前：
  - 邀请到的员工仍然无法激活。
  - 删除模板不会经过退役，并发时仍可能删除被引用的模板。
- **前端与 mock 未同步**：本轮没有修改 `web/` 下的契约、mock 和页面，以下行为与 Go 实现不一致：
  - mock 中冻结店铺不能选店；Go 实现允许进入，只裁剪权限。
  - mock 邀请的账号使用固定密码 `voyacart`；Go 实现需要激活码。
  - mock 的待审版本只返回标题和类目。
  - 商家编辑页的提示仍写着“属性与详情保存后立即生效”。
- **product 店铺数据**：没有从 merchant 同步。本库没有店铺行时，冻结检查会放行，只能依靠网关的权限裁剪。
- **冻结时没有批量下架**：06 A-MER-04 要求冻结店铺时下架商品。当前只在买家侧隐藏，商品状态没有改为下架。
- **没有清退接口**：只有当店铺状态已经是 terminated 时，`SHOP_TERMINATED` 才会生效；06 A-MER-05 的清退流程尚未实现。
- **外部链路**：没有验证真实 RocketMQ 投递和跨进程 Kitex 调用。本分支尚未合入主线，也没有在主线最新提交上复跑。

### 完整重审关联版本

- 基线：`4fc8ff0`。
- 修复提交：`de701f3`（问题 1）、`2411c3c`（问题 2）、`c2a9b3f`（问题 3）、`18b8ad7`（问题 4）、`d3b79e9`（问题 5）、`334c294`（问题 6）。
- 文档提交：包含本节、索引和 `docs/platform` 同步的提交，即 `334c294` 的下一个提交。
