# 商品目录数据卡

## 来源及用途

当前 Web 模拟网关维护本地生成的商品目录：

- `src/main/resources/catalog/catalog.json` 来自 `data/catalog-demo.jsonl.gz`，由 [build_catalog.py](../../web/mock-server/scripts/build_catalog.py) 和图片注册表生成。
- `src/main/resources/catalog/catalog-import.json` 来自 `data/catalog-esci-v2.jsonl.gz` 及已整理的中文翻译缓存，由 [build_import.py](../../web/mock-server/scripts/build_import.py) 生成。
- `data/catalog-v1.jsonl` 至 `data/catalog-v3.jsonl`、ESCI 各版目录及 `data/esci/` 是商品源数据和加工资料。目录中的价格、库存、店铺、运费和销售指标用于开发与测试。

Go 业务运行从 MySQL 商品服务及 Elasticsearch 增量索引提供权威业务读写，数据库通过部署流程初始化。三端模拟网关用于独立前端开发。

## 许可与来源

Amazon Shopping Queries Dataset（ESCI）采用固定来源版本 `7916cdf6ab75a462e77f20ab40428a10923998d5`，数据来源记录为 [source.json](../../data/esci/source.json)。已保留该固定版本的 [LICENSE](../../third_party/esci-data/LICENSE) 和 [NOTICE](../../third_party/esci-data/NOTICE)。合成加工和翻译不代表原平台或商家的实时事实。

图片来源与许可另见 [商品媒体说明](../../web/packages/ui/public/products/README.md)。

## 数据更新约定

跨站点商品身份由平台、站点和外部商品编号共同标识。生成脚本及样例数据不得覆盖实际业务数据库的商品与库存。源目录下载和加工为独立维护任务，重建目录后须核对图片映射、条目数及前端模拟网关测试。

维护者需要重新下载原始 ESCI 文件时，可在独立 Python 环境安装 `httpx` 并调用 [download.py](../../scripts/esci/download.py) 导出的 `download(raw, manifest, client)`。原始文件写入忽略的 `data/raw/`，下载程序会核对固定来源版本与内容指纹。该工具与商品翻译及目录生成属于独立的数据维护脚本。
