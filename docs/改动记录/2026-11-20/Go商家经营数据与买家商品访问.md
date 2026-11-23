# 商家经营数据与买家商品访问

2026-11-20（Asia/Shanghai）。领域与 IDL 源提交 `3f28320`，网关、运行配置与前端提交 `1d9f337`。前序评价与秒杀审阅修复可单独合入 `7474503`。

## 交付与口径

- 商家 `GET /data/trends` 和 `GET /data/product-ranking` 每次验证当前员工的 `data.view`，店铺只取登录会话。北京时间首尾日期均包含，最多 92 天；今日以同一毫秒截止，历史日按次日零点排除边界。无记录日补零，下游错误返回失败。
- 订单域跨全部 64 个逻辑分片统计已支付、已发货、已完成的店铺子单。榜单按 SPU 汇总订单行实付和件数，使用最近订单行的标题和图片，按所选指标降序、商品 ID 升序取前十。订单实付包含运费，商品行实付采用订单既有分摊。退款取售后到达 refunded 的终态更新时间和金额，所以支付日与退款日可以不同。
- 买家详情成功展示后才发 `POST /products/:id/views`。游客用北京时间当日到期的第一方 HttpOnly Cookie；登录买家用已验证会话。商品域确认商品在售且店铺有效，从商品取得店铺，在数据库用同一时钟派生日期及当日访客摘要。每店、日、访客、商品唯一；同店同日跨商品按首次来源计一位。来源为搜索、推荐流、店铺、活动、助手和直接或其他。
- 期间访客合计是各日去重数之和；转化为支付子单数除以该合计，退款率为期间成功退款金额除以实付金额，分母为零按现有经营页约定返回零。工作台员工另有 `data.view` 时展示今日及昨日同时段的访客和转化，昨日基数为零时同比为空。
- 关键源码为 `gateways/merchant-gateway/shop_data.go`、`gateways/buyer-gateway/product_visit.go`、订单 `shop_stats.go`、售后 `shop_refunds.go` 与商品 `shop_traffic.go`。真实业务数据库未执行迁移。

## 集成与回滚

整合其他方法之后，从仓库根目录生成 Go 绑定。生成器 Kitex v0.16.3，thriftgo v0.4.5。本次生成并逐文件复核了 17 份输出；经营数据两个代码提交只包含 IDL 源。见[生成输出](../../../eval/verification/2026-11-20-merchant-followup/data-generate.log)和[指纹](../../../eval/verification/2026-11-20-merchant-followup/generated.sha256)。

```sh
export PATH="$HOME/go/bin:$PATH" GOCACHE=/tmp/voyacart-gocache
for idl in order aftersale product; do
  kitex -module github.com/Zesadv7/voyacart-agent -gen-path api/gen "api/idl/$idl.thrift" || exit 1
done
```

先整合并按序发布各服务的迁移。商品用 `0018_shop_product_visit`，售后用 `0014_shop_refund_stats`。迁移器允许新版本在末尾跳号；已应用高编号后再插入低编号会拒绝执行。发布前将主线全部低编号放入同一迁移集。运行 platform-secrets 生成独立凭据，买家网关和商品域共享 `buyer_visit_rpc_key`，商家网关和三个统计域共享 `shop_stats_rpc_key`。先部署支持新方法的域服务，再部署网关和页面。应用回滚可保留新增表和索引；商品 down 会清空访问历史，只有明确放弃数据时才执行。索引 down 只删除本次售后索引。

## 验收与限制

- 同一组隔离 MySQL / Redis，测试使用临时逻辑库并串行迁移。新迁移真实 up、重复执行、历史补插拒绝和 down 均验证。分片边界与跨店排序、退款终态、并发重放、首来源、HTTP 权限、伪造店铺、错误传播有[原始用例输出](../../../eval/verification/2026-11-20-merchant-followup/data-verification.log)和[最终工作台与网关复测](../../../eval/verification/2026-11-20-merchant-followup/data-http-final.log)。首次订单断言执行后临时库清理超时，延长专用测试夹具清理等待后复测通过，见[首轮日志](../../../eval/verification/2026-11-20-merchant-followup/data-domains.log)。
- 买家和商家使用 Hertz 正式 HTTP 路由，三个 Go 领域走本机 Kitex TCP 和真实 MySQL；商家员工权限由测试适配器提供，签名及 Redis 会话实际验证。6 次访问产生 5 行商品访问，本店 UV 2，搜索和助手各 1，另一店未混入。本店支付 900 分、订单 1、退款 90 分、转化 0.5；商品行 800 分、2 件。见[买家写入和角色隔离](../../../eval/verification/2026-11-20-merchant-followup/chain-run1/buyer.log)、[商家回读](../../../eval/verification/2026-11-20-merchant-followup/chain-run1/merchant.log)和[探针入口](../../../eval/verification/2026-11-20-merchant-followup/shop-chain/run.py)。
- Go 全仓短测通过；三端 TypeScript 检查通过。买家组件测试 29 项、商家 22 项通过。首次并行前端运行及买家购物车等待曾超时；单工作进程复测通过。详情页测试首次夹具违反正式商品详情图片约定，修正夹具后验证预取零次、显示一次。见[Go](../../../eval/verification/2026-11-20-merchant-followup/data-short-final.log)、[类型检查](../../../eval/verification/2026-11-20-merchant-followup/data-types-final.log)、[买家组件](../../../eval/verification/2026-11-20-merchant-followup/data-web-buyer-final.log)、[商家组件](../../../eval/verification/2026-11-20-merchant-followup/data-web-merchant-retry.log)和[埋点测试](../../../eval/verification/2026-11-20-merchant-followup/data-pdp-final.log)。
- 历史访客从埋点启用起积累。清除 Cookie、切换设备或从游客转登录会改变访客身份。三域共享截止时间，各自读取本域已提交数据；高并发延迟、真实经营效果与生产发布尚未验收。资源清理由容器 ID 及本轮标签核对，见[环境复核](../../../eval/verification/2026-11-20-merchant-followup/docker-after.log)。
