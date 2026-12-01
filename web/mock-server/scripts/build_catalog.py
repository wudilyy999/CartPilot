"""从 Voyacart 演示目录生成前端模拟数据使用的商品目录（人民币分、店铺、类目）。"""
import gzip, json, re, sys, collections, pathlib

ROOT = pathlib.Path(__file__).resolve().parents[3]
SRC = ROOT / "data" / "catalog-demo.jsonl.gz"
OUT = ROOT / "src" / "main" / "resources" / "catalog" / "catalog.json"
PRODUCT_IMAGES = json.loads((pathlib.Path(__file__).resolve().parents[1] / "data" / "product-images.json").read_text())["products"]
RATE = {"CNY": 1.0, "USD": 7.2, "EUR": 7.8, "JPY": 0.048, "SGD": 5.4}

CATEGORIES = [
    ("c-digital", "数码", "数码配件", "声音、电力与连接"),
    ("c-travel", "出行", "旅行装备", "为远行打包"),
    ("c-outdoor", "户外", "户外运动", "山野与营地"),
    ("c-home", "家居", "家居生活", "让家更舒服"),
    ("c-kitchen", "厨房", "厨房餐饮", "从一杯好咖啡开始"),
    ("c-beauty", "个护", "美妆个护", "每天的洗护与修整"),
    ("c-office", "办公", "办公学习", "专注的桌面"),
    ("c-family", "母婴宠物", "母婴宠物", "孩子与宠物的日常用品"),
]
CAT_BY_SRC = {c[2]: c for c in CATEGORIES}
SHOPS = [
    ("s-roamix", "Roamix 官方旗舰店", "Roamix", "一套出行与生活的基础装备。", None),
    ("s-sonic", "声电研究所", "SONIC LAB", "耳机、充电与一切让设备保持在线的东西。", "数码配件"),
    ("s-voyage", "远行社", "VOYAGE", "登机箱、收纳与长途飞行的小物。", "旅行装备"),
    ("s-summit", "山野制造", "SUMMIT", "徒步、露营与高海拔装备。", "户外运动"),
    ("s-clay", "陶与木", "CLAY & WOOD", "手作器物与天然材质的家。", "家居生活"),
    ("s-brew", "慢煮", "SLOW BREW", "手冲、餐具与厨房里的耐心。", "厨房餐饮"),
    ("s-ritual", "日常仪式", "RITUAL", "洗护与睡眠的细节。", "美妆个护"),
    ("s-desk", "桌面计划", "DESK PLAN", "让桌面安静下来的工具。", "办公学习"),
    ("s-nest", "小窝", "NEST", "给孩子与宠物的温柔用品。", "母婴宠物"),
]
ROAMIX_TITLES = {
    "GX-01": "徒步登山背包 防泼水",
    "GX-02": "U 型航空颈枕 可拆洗",
    "GX-03": "铝框万向轮行李箱",
    "GX-04": "衣物压缩收纳袋套装",
    "GX-05": "氮化镓快充充电器",
    "GX-06": "降噪蓝牙耳机",
    "GX-07": "USB-C 多功能扩展坞",
    "GX-08": "轻薄移动电源",
    "GX-09": "纯棉遮光窗帘",
    "GX-10": "粗陶釉面马克杯",
    "GX-11": "棉麻衣物收纳箱",
    "GX-12": "铝合金折叠晾衣架",
    "GX-13": "充电式露营灯",
    "GX-14": "铝合金登山杖",
    "GX-15": "鸭绒户外睡袋",
    "GX-16": "户外真空保温壶",
    "GX-17": "便携电动剃须刀",
    "GX-18": "玻璃洗漱分装瓶",
    "GX-19": "折叠旅行吹风机",
    "GX-20": "纯棉洁面巾",
    "GX-21": "硼硅玻璃密封餐盒",
    "GX-22": "便携不锈钢餐具",
    "GX-23": "细嘴手冲咖啡壶",
    "GX-24": "硅胶食品保鲜袋",
    "GX-25": "铝合金阅读台灯",
    "GX-26": "铝合金笔记本支架",
    "GX-27": "无线办公鼠标",
    "GX-28": "棉布文件收纳夹",
    "GX-29": "透气宠物航空包",
    "GX-30": "不锈钢宠物饮水器",
    "GX-31": "婴儿纯棉纱布浴巾",
    "GX-32": "不锈钢宠物梳毛刷",
}
COLORS = {"石墨黑": "#2b2b2e", "雾灰": "#a7a9ad"}


def yuan_to_cents(amount, currency):
    cny = amount * RATE[currency]
    whole = max(9, int(round(cny / 10.0)) * 10 - 1)  # 统一为 x9 元定价
    return whole * 100


def rows():
    with gzip.open(SRC, "rt") as f:
        for line in f:
            yield json.loads(line)


def main():
    data = list(rows())
    curated = [r for r in data if re.match(r"P10\d\d$", r["product_id"])]
    roamix = [r for r in data if r["product_id"].startswith("P3") and r["brand"] == "Roamix" and r["title"].startswith("Roamix ")]
    products = []
    sales_seed = 0

    for r in curated:
        cat = CAT_BY_SRC[r["category"]]
        shop = next(s for s in SHOPS if s[4] == r["category"])
        skus = []
        for i, s in enumerate(r["skus"]):
            skus.append({
                "id": f"{r['product_id']}-S{i+1}",
                "spec": {"款式": s["spec"]},
                "price_cents": yuan_to_cents(s["price_major"], s["currency"]),
                "stock": s["stock"],
            })
        sales_seed += 37
        products.append({
            "id": r["product_id"],
            "title": (r["title"].replace(r["brand"] + " ", "", 1) if r["title"].startswith(r["brand"]) else r["title"]).replace("行李称", "行李秤"),
            "brand": r["brand"],
            "category_id": cat[0],
            "shop_id": shop[0],
            "subtitle": " · ".join(h["detail"] for h in r["highlights"]),
            "description": r["description"].replace("称", "秤"),
            "highlights": [{"label": h["label"], "detail": h["detail"]} for h in r["highlights"]],
            "attributes": {
                "产地": r.get("origin_country", ""),
                "重量": f"{r['weight_kg']} kg" if r.get("weight_kg") else "",
                "材质": "、".join(r.get("material_tags") or []),
            },
            "spec_dims": ["款式"],
            "skus": skus,
            "rating": r["rating_summary"]["average"],
            "review_count": r["rating_summary"]["review_count"],
            "sales": 120 + (sales_seed * 97) % 4800,
            "image": PRODUCT_IMAGES[r["product_id"]],
            "source": "curated",
            "source_ref": r["product_id"],
        })

    families = collections.OrderedDict()
    for r in roamix:
        m = re.match(r"Roamix (\S+) (GX-\d+)-(\d) (.*)", r["title"])
        if not m:
            continue
        name, family, tier, spec = m.groups()
        families.setdefault(family, {"name": name, "category": r["category"], "tiers": {}, "row": r})
        tiers = families[family]["tiers"]
        if spec not in tiers or r["skus"][0]["currency"] == "CNY":
            tiers[spec] = (int(tier), r)

    for family, f in families.items():
        cat = CAT_BY_SRC[f["category"]]
        skus = []
        for spec, (tier, r) in sorted(f["tiers"].items(), key=lambda kv: kv[1][0]):
            for j, s in enumerate(r["skus"]):
                skus.append({
                    "id": f"R{family[3:]}-{tier}{j+1}",
                    "spec": {"规格": spec, "颜色": s["spec"]},
                    "price_cents": yuan_to_cents(s["price_major"], s["currency"]),
                    "stock": s["stock"],
                })
        base = f["row"]
        sales_seed += 53
        products.append({
            "id": f"R{family[3:]}",
            "title": ROAMIX_TITLES[family],
            "brand": "Roamix",
            "category_id": cat[0],
            "shop_id": "s-roamix",
            "subtitle": base["description"].split("。")[0],
            "description": base["description"].split("。")[0] + "。三档规格，按需选择。",
            "highlights": [],
            "attributes": {"产地": base.get("origin_country", ""), "材质": "、".join(base.get("material_tags") or [])},
            "spec_dims": ["规格", "颜色"],
            "skus": skus,
            "rating": base["rating_summary"]["average"],
            "review_count": base["rating_summary"]["review_count"],
            "sales": 300 + (sales_seed * 131) % 9000,
            "image": PRODUCT_IMAGES[f"R{family[3:]}"],
            "source": "roamix",
            "source_ref": family,
        })

    out = {
        "notice": "商品标题与描述来自 Voyacart 演示目录；价格、库存、销量与店铺归属为合成数据。",
        "categories": [{"id": c[0], "name": c[1], "tagline": c[3]} for c in CATEGORIES],
        "shops": [{"id": s[0], "name": s[1], "wordmark": s[2], "intro": s[3]} for s in SHOPS],
        "colors": COLORS,
        "products": products,
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    OUT.write_text(json.dumps(out, ensure_ascii=False, indent=1))
    print(collections.Counter(p["image"] for p in products))
    print(len(products), "products", collections.Counter(p["category_id"] for p in products))


if __name__ == "__main__":
    sys.exit(main())
