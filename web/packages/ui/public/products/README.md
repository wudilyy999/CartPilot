# 商品图片与来源

本目录是三个前端共用的静态商品图库。2026-11-13 补齐 92 件目录商品，共 67 张 WebP：10 张现成照片、28 张新增生成示意图、29 张从项目已有生成图集裁出的单格。同类商品可以共用配图。

图片用于虚构商品的外观展示，不证明具体 SKU 的颜色、品牌、材质、数量或尺寸。生成图不能作为实物照片、检验报告或品质凭证使用。

商品 ID 到文件名的精确映射、生成提示词和来源记录位于 `web/mock-server/data/product-images.json`；目录生成脚本直接读取这个映射。各图的许可独立于项目代码许可。

## 现成照片

所有照片保留完整主体，补成正方形底图、缩放并转为 WebP；作者、许可与来源同时写入图片元数据。浏览器可查看同目录的 `credits.html`。

| 文件 | 作者 | 原始页面 | 许可 |
|---|---|---|---|
| `mouse.webp` | Barry A | [Unsplash](https://unsplash.com/photos/O5CZSXxT8NE) | [Unsplash License](https://unsplash.com/license) |
| `cutlery.webp` | Good Soul Shop | [Unsplash](https://unsplash.com/photos/2qk6Y3VFHzk) | [Unsplash License](https://unsplash.com/license) |
| `metal-cutlery.webp` | Behrouz Alimardani | [Pexels](https://www.pexels.com/photo/silver-spoon-and-fork-on-black-surface-10613356/) | [Pexels License](https://www.pexels.com/license/) |
| `glass-pour-over.webp` | Roberto Rentería | [Unsplash](https://unsplash.com/photos/eUQhSQn4zkY) | [Unsplash License](https://unsplash.com/license) |
| `garment-steamer.webp` | Mohammad abasi | [Pexels](https://www.pexels.com/photo/elegant-handheld-garment-steamer-with-towels-30238392/) | [Pexels License](https://www.pexels.com/license/) |
| `sleeping-pad.webp` | Mykhailo Petrushchak | [Pexels](https://www.pexels.com/photo/camping-gear-inflatable-pillow-on-sleeping-pad-31443013/) | [Pexels License](https://www.pexels.com/license/) |
| `climbing-rope.webp` | Warren Yip | [Pexels](https://www.pexels.com/photo/colorful-climbing-ropes-coiled-on-concrete-32063437/) | [Pexels License](https://www.pexels.com/license/) |
| `umbrella.webp` | Kritzolina | [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Folding_umbrella_01.jpg) | [CC BY-SA 4.0](https://creativecommons.org/licenses/by-sa/4.0/) |
| `towel.webp` | User:Mattes | [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Mikrofaser-Handtuch_f%C3%BCr_Unterwegs.JPG) | [CC BY 2.0 DE](https://creativecommons.org/licenses/by/2.0/de/deed.en) |
| `silicone-earplugs.webp` | Light current | [Wikimedia Commons](https://commons.wikimedia.org/wiki/File:Musicians_orange_plugs.jpg) | [CC BY 2.5](https://creativecommons.org/licenses/by/2.5/) |

`umbrella.webp` 的改编版本继续按 CC BY-SA 4.0 提供；不改变其他图片或项目代码的许可。转载上述 CC 图片时须连同作者、原始页面、许可与改动说明一并保留。

## 生成示意图

- 新增图片通过内置 image_gen 分别生成，提示词完整记录在映射文件的 `assets` 下；只做尺寸和格式处理后写入本目录。
- 复用图来自 `frontend/public/products/catalog-atlas-a-v1.png`、`catalog-atlas-b-v1.png`。原始生成记录为 `frontend/public/products/generation-20261010.json`，裁切位置记录在映射文件中。
- 本目录没有引入品牌官网或电商平台的商品实拍，也不依赖站外图片请求。
