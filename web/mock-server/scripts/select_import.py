"""从 ESCI v2 外文目录挑选待翻译的导入商品候选：按一级分类配额、去重、限制单一品牌数量。"""
import gzip, json, pathlib, re, sys

ROOT = pathlib.Path(__file__).resolve().parents[3]
SRC = ROOT / "data" / "catalog-esci-v2.jsonl.gz"
OUT = ROOT / "web" / ".artifacts" / "import-candidates"
QUOTA = {"美妆个护": 520, "家居生活": 520, "厨房餐饮": 480, "户外运动": 480, "数码配件": 480, "母婴宠物": 360, "办公学习": 280, "旅行装备": 180}
BRAND_CAP = 15
PARTS = 3


def select_candidates(rows):
    rows = [r for r in rows if r["category"] in QUOTA and r["brand"] and 20 <= len(r["title"]) <= 160]
    rows.sort(key=lambda r: (not r["description"], r["product_id"]))
    seen, brands, picked = set(), {}, {c: [] for c in QUOTA}
    for r in rows:
        key = re.sub(r"\W+", "", r["title"].lower())[:24]
        brand = r["brand"].lower()
        if key in seen or brands.get(brand, 0) >= BRAND_CAP or len(picked[r["category"]]) >= QUOTA[r["category"]]:
            continue
        seen.add(key)
        brands[brand] = brands.get(brand, 0) + 1
        picked[r["category"]].append(r)
    chosen = sorted((r for group in picked.values() for r in group), key=lambda r: r["product_id"])
    return chosen, {c: len(g) for c, g in picked.items()}


def main():
    with gzip.open(SRC, "rt") as stream:
        chosen, counts = select_candidates(json.loads(line) for line in stream)
    OUT.mkdir(parents=True, exist_ok=True)
    for part in range(PARTS):
        with open(OUT / f"part-{part + 1}.jsonl", "w") as f:
            for r in chosen[part::PARTS]:
                f.write(json.dumps({"id": r["product_id"], "lang": r["source_language"], "category": r["category"], "brand": r["brand"], "title": r["title"], "description": r["description"][:300]}, ensure_ascii=False) + "\n")
    print(len(chosen), counts)


if __name__ == "__main__":
    sys.exit(main())
