"""把翻译好的外文导入商品合成为模拟网关的扩充目录 data/catalog-import.json（人民币分、新店铺、无图占位）。"""
import argparse, gzip, json, pathlib, re, sys, collections, unicodedata

from select_import import select_candidates

ROOT = pathlib.Path(__file__).resolve().parents[3]
SRC = ROOT / "data" / "catalog-esci-v2.jsonl.gz"
ZH = pathlib.Path(__file__).parent / "data" / "import-zh"
OUT = pathlib.Path(__file__).resolve().parents[1] / "data" / "catalog-import.json"
DRAFT_OUT = ROOT / "web" / ".artifacts" / "catalog-import.draft.json"
BRAND_NAMES = json.loads((pathlib.Path(__file__).parent / "data" / "brand-names.json").read_text())
KANA = re.compile(r"[\u3040-\u30ff]")
RATE = {"CNY": 1.0, "USD": 7.2, "EUR": 7.8, "JPY": 0.048}
SOURCE_SITE = {"es": "西班牙站", "jp": "日本站", "us": "美国站"}
CATEGORY = {"数码配件": "c-digital", "旅行装备": "c-travel", "户外运动": "c-outdoor", "家居生活": "c-home", "厨房餐饮": "c-kitchen", "美妆个护": "c-beauty", "办公学习": "c-office", "母婴宠物": "c-family"}
# 二级分类 → 缺图占位图标键（与 packages/ui ProductImage 的 FALLBACK 对应）
KIND_ICON = {
    "耳机": "headphones", "音箱": "speaker", "充电器": "charger", "移动电源": "power-bank", "数据配件": "dock", "手机配件": "phone", "电脑配件": "keyboard",
    "存储": "storage", "摄影配件": "camera", "智能穿戴": "watch", "小电器": "fan",
    "行李箱": "suitcase", "背包": "backpack", "收纳整理": "packing-cube", "颈枕眼罩": "neck-pillow", "行李配件": "luggage-tag", "旅行洗护": "travel-bottles",
    "帐篷": "tent", "露营家具": "camp-chair", "睡袋睡垫": "sleeping-bag", "照明": "lantern", "登山装备": "trekking-pole", "健身器材": "dumbbell", "骑行": "bike",
    "水上运动": "waves", "垂钓": "fish", "运动服饰": "shirt", "运动鞋": "footprints", "水壶": "bottle",
    "收纳箱": "storage-box", "毛巾布艺": "towel", "床品": "bed", "清洁用品": "spray", "灯具": "lamp", "装饰摆件": "decor", "香薰": "aroma", "卫浴": "shower",
    "晾晒熨烫": "drying-rack", "窗帘": "curtain", "雨具": "umbrella", "工具五金": "wrench", "园艺": "sprout", "家居小物": "sofa",
    "锅具炊具": "cooking-pot", "刀具砧板": "knife", "餐具": "cutlery", "杯具茶具": "mug", "咖啡器具": "pour-over", "保鲜": "food-bag", "厨房小电": "microwave",
    "烘焙": "cake", "厨房工具": "chef",
    "护肤": "skincare", "彩妆": "makeup", "洗发护发": "shampoo", "身体护理": "body-care", "口腔护理": "smile", "香水": "perfume", "剃须刀": "shaver",
    "吹风机": "hair-dryer", "美发工具": "brush", "美甲": "nail", "分装瓶": "travel-bottles",
    "宠物食品": "pet-food", "宠物用品": "pet-fountain", "宠物玩具": "pet-toy", "宠物出行": "pet-carrier", "宠物喂水": "pet-fountain", "宠物清洁": "pet-brush",
    "婴儿用品": "baby", "儿童玩具": "toy", "母婴洗护": "bath",
    "文具": "scissors", "本册纸张": "notebook", "书写工具": "pen", "文件收纳": "folder", "台灯": "desk-lamp", "支架": "laptop-stand", "鼠标": "mouse",
    "办公设备": "printer", "美术用品": "palette",
}
# 店铺按经营范围接收商品：(店铺 id, 新店资料或 None 表示已有店铺, 经营的二级分类)；未列出的二级分类归该一级分类的第一家店
SHOPS = {
    "c-digital": [("s-sonic", None, ["耳机", "音箱"]), ("s-volt", ("电力工坊", "VOLT WORKS", "充电器、移动电源与线材，出门不怕没电。"), ["充电器", "移动电源", "数据配件", "小电器"]),
                  ("s-pixel", ("像素控", "PIXEL", "手机、电脑与摄影周边。"), ["手机配件", "电脑配件", "存储", "摄影配件"]), ("s-beat", ("节拍数码", "BEAT", "耳机音箱与智能穿戴。"), ["智能穿戴"])],
    "c-travel": [("s-voyage", None, ["行李箱", "行李配件", "颈枕眼罩"]), ("s-gobag", ("行囊", "GOBAG", "背包与旅行收纳，一次装好。"), ["背包", "收纳整理", "旅行洗护"])],
    "c-outdoor": [("s-summit", None, ["登山装备", "照明", "水壶"]), ("s-camp", ("野营地", "CAMPSITE", "帐篷、睡袋与营地家具。"), ["帐篷", "露营家具", "睡袋睡垫"]),
                  ("s-move", ("动起来", "MOVE", "健身、骑行与运动服饰。"), ["健身器材", "骑行", "运动服饰", "运动鞋"]), ("s-lake", ("湖畔", "LAKESIDE", "垂钓与水上运动。"), ["水上运动", "垂钓"])],
    "c-home": [("s-clay", None, ["装饰摆件", "香薰", "灯具"]), ("s-nook", ("角落生活", "NOOK", "收纳、清洁与家里的小物。"), ["收纳箱", "清洁用品", "家居小物", "晾晒熨烫", "雨具"]),
               ("s-linen", ("棉麻集", "LINEN", "床品、毛巾、窗帘与卫浴布艺。"), ["毛巾布艺", "床品", "窗帘", "卫浴"]), ("s-tool", ("五金铺", "TOOLBOX", "工具五金与园艺。"), ["工具五金", "园艺"])],
    "c-kitchen": [("s-brew", None, ["咖啡器具", "杯具茶具"]), ("s-wok", ("锅气", "WOK", "锅具、刀具、餐具与厨房工具。"), ["锅具炊具", "刀具砧板", "餐具", "厨房工具", "保鲜"]),
                  ("s-bake", ("烘焙坊", "BAKE", "烘焙模具与厨房小电。"), ["烘焙", "厨房小电"])],
    "c-beauty": [("s-ritual", None, ["口腔护理", "剃须刀", "分装瓶"]), ("s-bloom", ("花漾", "BLOOM", "护肤、彩妆与美甲。"), ["护肤", "彩妆", "美甲"]),
                 ("s-salon", ("发型屋", "SALON", "洗护与美发工具。"), ["洗发护发", "美发工具", "吹风机"]), ("s-scent", ("气味图书馆", "SCENT", "香水与身体护理。"), ["香水", "身体护理"])],
    "c-office": [("s-desk", None, ["台灯", "支架", "鼠标", "文件收纳"]), ("s-paper", ("纸上", "PAPER", "本册、书写与美术用品。"), ["本册纸张", "书写工具", "美术用品", "文具"]),
                 ("s-work", ("工位", "WORKSPACE", "办公设备与桌面配件。"), ["办公设备"])],
    "c-family": [("s-nest", None, ["母婴洗护"]), ("s-paw", ("毛孩子", "PAW", "狗狗与宠物的食品、玩具和日常用品。"), ["宠物食品", "宠物玩具", "宠物用品", "宠物出行"]),
                 ("s-kid", ("小童年", "KIDDO", "婴儿用品与儿童玩具。"), ["婴儿用品", "儿童玩具"]), ("s-meow", ("喵星球", "MEOW", "猫咪喂水、清洁与日常护理。"), ["宠物喂水", "宠物清洁"])],
}


def brand_name(raw):
    """日文品牌名：括号里有拉丁字母写法时取它，否则查人工整理的对照表（缺项直接报错）。"""
    if raw in BRAND_NAMES:
        return BRAND_NAMES[raw]
    name = unicodedata.normalize("NFKC", raw).replace("\u3000", " ").strip()
    if not KANA.search(name):
        return name
    for part in re.fullmatch(r"(.*?)\s*[(（](.*?)[)）]\s*", name).groups():
        if part and not KANA.search(part) and re.search(r"[A-Za-z]", part):
            return part.strip()
    raise KeyError(raw)


def yuan_to_cents(amount, currency):
    cny = amount * RATE[currency]
    return max(9, int(round(cny / 10.0)) * 10 - 1) * 100


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--draft", action="store_true", help="允许不完整的翻译批次，仅写入草稿目录")
    draft = parser.parse_args().draft

    with gzip.open(SRC, "rt") as stream:
        source = {r["product_id"]: r for r in map(json.loads, stream)}
    rows = [json.loads(line) for part in sorted(ZH.glob("part-*.zh.jsonl")) for line in open(part)]
    if not draft:
        # 每个候选都必须有一条翻译决定，包括不上架的候选。
        candidates, _ = select_candidates(source.values())
        expected = {r["product_id"] for r in candidates}
        counts = collections.Counter(r["id"] for r in rows)
        missing = sorted(expected - counts.keys())
        unexpected = sorted(counts.keys() - expected)
        duplicates = sorted(key for key, count in counts.items() if count > 1)
        if missing or unexpected or duplicates:
            raise SystemExit(
                f"翻译候选不匹配：缺少 {len(missing)} 条 {missing[:5]}，"
                f"额外 {len(unexpected)} 条 {unexpected[:5]}，重复 {len(duplicates)} 个 ID {duplicates[:5]}"
            )
    invalid_decisions = [r["id"] for r in rows if type(r.get("keep")) is not bool]
    if invalid_decisions:
        raise SystemExit(f"{len(invalid_decisions)} 条上架决定不是布尔值：{invalid_decisions[:5]}")
    kinds = json.loads((ZH / "kinds.json").read_text())
    kept = sorted((r for r in rows if r["keep"]), key=lambda r: r["id"])
    invalid = [r["id"] for r in kept if r["kind"] not in kinds[r["category"]]]
    if invalid and not draft:
        raise SystemExit(f"{len(invalid)} 条二级分类不合法，先修正翻译结果：{invalid[:5]}")
    kept = [r for r in kept if r["id"] not in invalid]
    shops, products = [], []
    for cat_shops in SHOPS.values():
        shops += [{"id": sid, "name": meta[0], "wordmark": meta[1], "intro": meta[2]} for sid, meta, _ in cat_shops if meta]
    for r in kept:
        s = source[r["id"]]
        cat = CATEGORY[r["category"]]
        shop_id = next((sid for sid, _, kinds_of in SHOPS[cat] if r["kind"] in kinds_of), SHOPS[cat][0][0])
        seed = int(r["id"][1:])
        base = yuan_to_cents(s["skus"][0]["price_major"], s["skus"][0]["currency"])
        products.append({
            "id": f"I{seed}",
            "title": r["title"],
            "brand": brand_name(s["brand"]),
            "category_id": cat,
            "shop_id": shop_id,
            "kind": r["kind"],
            "subtitle": r["subtitle"],
            "description": r["description"],
            "highlights": [],
            "attributes": {"来源站点": SOURCE_SITE[s["source_locale"]]},
            "spec_dims": ["规格"],
            "skus": [{"id": f"I{seed}-S1", "spec": {"规格": "标准装"}, "price_cents": base, "stock": (seed * 37) % 180 + (0 if seed % 23 == 0 else 6)}],
            "rating": round(4.2 + (seed % 8) / 10, 1),
            "review_count": (seed * 13) % 900 + 3,
            "sales": (seed * 71) % 6000 + 20,
            "image": f"placeholder/{KIND_ICON[r['kind']]}",
            "source": "esci",
            "source_ref": r["id"],
        })
    output = DRAFT_OUT if draft else OUT
    if draft:
        output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(json.dumps({"notice": "导入商品译自公开外文商品数据集，来源站点不代表制造产地；价格、库存、销量与店铺归属为合成数据；暂无实拍图。", "shops": shops, "products": products}, ensure_ascii=False, separators=(",", ":")))
    print(len(products), "products", len(shops), "new shops", dict(collections.Counter(p["category_id"] for p in products)))


if __name__ == "__main__":
    sys.exit(main())
