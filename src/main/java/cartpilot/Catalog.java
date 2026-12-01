package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import java.util.stream.*;
import org.springframework.core.io.ClassPathResource;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/buyer/v1")
class Catalog {
  final Store db;
  final Map<String, Doc> products = new LinkedHashMap<>(),
      shops = new LinkedHashMap<>(),
      cats = new LinkedHashMap<>(),
      skus = new HashMap<>();

  Catalog(Store db) throws Exception {
    this.db = db;
    for (String file : List.of("catalog.json", "catalog-import.json"))
      try (var in = new ClassPathResource("catalog/" + file).getInputStream()) {
        var src = JSON.readValue(in, Doc.class);
        for (var c : src.rows("categories")) cats.put(c.s("id"), c);
        for (var s : src.rows("shops")) shops.put(s.s("id"), s.with("rating", 4.8, "followers", 0));
        for (var p : src.rows("products")) {
          products.put(p.s("id"), p.with("data_notice", src.s("notice")));
          for (var sku : p.rows("skus")) skus.put(sku.s("id"), sku.with("product_id", p.s("id")));
        }
      }
    db.write(
        () -> {
          var existing =
              new HashSet<>(db.sql.queryForList("select sku from inventory", String.class));
          db.sql.batchUpdate(
              "insert into inventory(sku,price,stock) values(?,?,?)",
              skus.values().stream()
                  .filter(s -> !existing.contains(s.s("id")))
                  .map(s -> new Object[] {s.s("id"), s.n("price_cents"), s.n("stock")})
                  .toList());
          return true;
        });
  }

  // 种子目录只读。商家变更以数据库中已提交的商品版本为准。
  List<Doc> assortment(boolean onlyOnSale) {
    var all = new LinkedHashMap<>(products);
    for (var edit : db.list("product", "catalog")) all.put(edit.s("id"), edit);
    var frozen = new HashSet<String>();
    for (var shop : db.list("shop", "catalog"))
      if (shop.s("status").equals("frozen")) frozen.add(shop.s("id"));
    return all.values().stream()
        .filter(p -> !onlyOnSale || onSale(p) && !frozen.contains(p.s("shop_id")))
        .toList();
  }

  static boolean onSale(Doc p) {
    return "on_sale".equals(p.getOrDefault("status", "on_sale"));
  }

  Doc catalogEntry(String id) {
    return db.find("product", "catalog", id)
        .orElseGet(() -> Optional.ofNullable(products.get(id)).orElseThrow(Fault::missing));
  }

  Doc product(String id) {
    var p = catalogEntry(id);
    if (!onSale(p) || !activeShop(p.s("shop_id"))) throw Fault.missing();
    return p;
  }

  boolean sellableSku(Doc p, String sku) {
    return onSale(p)
        && activeShop(p.s("shop_id"))
        && p.rows("skus").stream().anyMatch(s -> sku.equals(s.s("id")));
  }

  Doc sku(String id) {
    var s =
        db.find("sku", "catalog", id)
            .orElseGet(() -> Optional.ofNullable(skus.get(id)).orElseThrow(Fault::missing));
    return db.sql.queryForObject(
        "select price,stock from inventory where sku=?",
        (r, i) -> {
          int stock = r.getInt(2);
          return s.with(
              "price_cents",
              r.getInt(1),
              "stock",
              stock,
              "purchase_limit",
              Math.min(99, stock),
              "stock_state",
              stock == 0 ? "out" : stock < 5 ? "low" : "in_stock");
        },
        id);
  }

  Map<String, Doc> inventorySnapshot() {
    return db.sql.query(
        "select sku,price,stock from inventory",
        r -> {
          var result = new HashMap<String, Doc>();
          while (r.next())
            result.put(r.getString(1), d("price_cents", r.getInt(2), "stock", r.getInt(3)));
          return result;
        });
  }

  record Offers(Map<String, Integer> prices, Set<String> stocked, Map<String, Doc> shops) {
    int minPrice(Doc product) {
      return product.rows("skus").stream().mapToInt(s -> prices.get(s.s("id"))).min().orElseThrow();
    }
  }

  Doc card(Doc p, Offers offers) {
    return card(p, offers, offers.minPrice(p));
  }

  Doc card(Doc p, Offers offers, int price) {
    return d(
        "id",
        p.s("id"),
        "title",
        p.s("title"),
        "brand",
        p.s("brand"),
        "subtitle",
        p.s("subtitle"),
        "image",
        p.s("image"),
        "price_cents",
        price,
        "rating",
        p.get("rating"),
        "review_count",
        p.get("review_count"),
        "sales_label",
        "已售 " + p.s("sales"),
        "shop_name",
        offers.shops().get(p.s("shop_id")).s("name"),
        "tags",
        List.of());
  }

  Offers offers() {
    var prices = new HashMap<String, Integer>();
    var stocked = new HashSet<String>();
    db.sql.query(
        "select sku,price,stock from inventory",
        (org.springframework.jdbc.core.RowCallbackHandler)
            r -> {
              String id = r.getString(1);
              prices.put(id, r.getInt(2));
              if (r.getInt(3) > 0) stocked.add(id);
            });
    return new Offers(prices, stocked, shopIndex());
  }

  @GetMapping("/products/{id}")
  Doc buyerDetail(@PathVariable String id, @RequestAttribute(required = false) String owner) {
    var result = detail(id);
    if (owner != null) {
      result.put("favorited", db.find("favorite", owner, id).isPresent());
      var ids = product(id).rows("skus").stream().map(s -> s.s("id")).toList();
      result.put(
          "restock_alerts",
          db.list("reminder", owner).stream()
              .filter(
                  r ->
                      r.s("kind").equals("restock")
                          && r.s("status").equals("active")
                          && ids.contains(r.s("sku_id")))
              .map(r -> r.s("sku_id"))
              .toList());
    }
    return result;
  }

  Doc detail(String id) {
    var p = product(id);
    var ss = p.rows("skus").stream().map(s -> sku(s.s("id"))).toList();
    var attrs = p.obj("attributes");
    return p.with(
        "images",
        p.getOrDefault("images", List.of(p.s("image"))),
        "category",
        cats.get(p.s("category_id")),
        "attributes",
        attrs.entrySet().stream().map(e -> d("name", e.getKey(), "value", e.getValue())).toList(),
        "spec_dims",
        ((List<?>) p.get("spec_dims"))
            .stream()
                .map(
                    k ->
                        d(
                            "name",
                            k,
                            "values",
                            ss.stream().map(s -> s.obj("spec").get(k)).distinct().toList()))
                .toList(),
        "skus",
        ss,
        "sales_label",
        "已售 " + p.s("sales"),
        "shop",
        shop(p.s("shop_id")),
        "coupons",
        List.of(),
        "favorited",
        false,
        "restock_alerts",
        List.of());
  }

  @GetMapping("/categories")
  Doc categories() {
    return items(
        cats.values().stream()
            .map(
                c ->
                    c.with(
                        "children",
                        List.of(),
                        "product_count",
                        assortment(true).stream()
                            .filter(p -> p.s("category_id").equals(c.s("id")))
                            .count()))
            .toList());
  }

  @GetMapping("/home")
  Doc home() {
    var offers = offers();
    var featured = assortment(true).stream().limit(3).toList();
    return d(
        "hero",
        featured.stream()
            .map(
                p ->
                    d(
                        "product_id",
                        p.s("id"),
                        "title",
                        p.s("title"),
                        "subtitle",
                        p.s("subtitle"),
                        "image",
                        p.s("image"),
                        "theme",
                        "light"))
            .toList(),
        "categories",
        categories().get("items"),
        "editorial",
        List.of(),
        "products",
        featured.stream().map(p -> card(p, offers)).toList(),
        "assistant_prompt",
        d("title", "购物助手", "placeholder", "说说你想买什么", "suggestions", List.of("推荐旅行装备")));
  }

  @GetMapping("/home/feed")
  Doc feed(@RequestParam(defaultValue = "0") int cursor) {
    int off = Math.max(cursor, 0);
    var visible = assortment(true);
    var offers = offers();
    return d(
        "items",
        visible.stream().skip(off).limit(12).map(p -> card(p, offers)).toList(),
        "has_more",
        (long) off + 12 < visible.size(),
        "next_cursor",
        String.valueOf((long) off + 12));
  }

  @GetMapping("/search")
  Doc search(@RequestParam Map<String, String> params) {
    var q = d();
    q.putAll(params);
    var offers = offers();
    String text = q.s("q").toLowerCase(Locale.ROOT).strip();
    if (text.length() > 100) throw Fault.bad("q");
    String[] terms = text.split("\\s+");
    int min = q.containsKey("price_min_cents") ? q.n("price_min_cents") : 0;
    int max = q.containsKey("price_max_cents") ? q.n("price_max_cents") : Integer.MAX_VALUE;
    double rating = 0;
    if (q.containsKey("rating_min")) {
      try {
        rating = Double.parseDouble(q.s("rating_min"));
      } catch (NumberFormatException e) {
        throw Fault.bad("rating_min");
      }
      if (!Double.isFinite(rating) || rating < 0 || rating > 5) throw Fault.bad("rating_min");
    }
    record Hit(Doc product, int price) {}
    var hits = new ArrayList<Hit>();
    var categoryCounts = new LinkedHashMap<String, Integer>();
    var brandCounts = new LinkedHashMap<String, Integer>();
    int[] ranges = {0, 9900, 29900, 59900, Integer.MAX_VALUE};
    int[] buckets = new int[4];
    for (var p : assortment(true)) {
      String category = p.s("category_id"), brand = p.s("brand");
      String hay =
          String.join(
                  " ",
                  p.s("title"),
                  p.s("subtitle"),
                  p.s("kind"),
                  brand,
                  cats.getOrDefault(category, d()).s("name"))
              .toLowerCase(Locale.ROOT);
      if (Arrays.stream(terms).anyMatch(t -> !hay.contains(t))) continue;
      int price = offers.minPrice(p);
      categoryCounts.merge(category, 1, Integer::sum);
      for (int i = 0; i < 4; i++) if (price >= ranges[i] && price < ranges[i + 1]) buckets[i]++;
      if (!q.s("category_id").isBlank() && !category.equals(q.s("category_id"))) continue;
      brandCounts.merge(brand, 1, Integer::sum);
      if (!q.s("brand").isEmpty() && !brand.equals(q.s("brand"))
          || !q.s("kind").isEmpty() && !q.s("kind").equals(p.s("kind"))
          || price < min
          || price >= max
          || ((Number) p.get("rating")).doubleValue() < rating) continue;
      if (q.s("in_stock").equals("true")
          && p.rows("skus").stream().noneMatch(v -> offers.stocked.contains(v.s("id")))) continue;
      if (q.s("free_shipping").equals("true")
          && !Set.of("", "default").contains(p.s("shipping_template_id"))) continue;
      hits.add(new Hit(p, price));
    }
    Comparator<Hit> sorter =
        switch (q.s("sort")) {
          case "price_asc" -> Comparator.comparingInt(Hit::price);
          case "price_desc" -> Comparator.comparingInt(Hit::price).reversed();
          case "sales" -> Comparator.comparingInt((Hit h) -> h.product.n("sales")).reversed();
          default ->
              Comparator.comparingDouble(
                      (Hit h) -> ((Number) h.product.get("rating")).doubleValue())
                  .reversed()
                  .thenComparing(
                      Comparator.comparingInt((Hit h) -> h.product.n("sales")).reversed());
        };
    hits.sort(sorter.thenComparing(h -> h.product.s("id")));
    int page = q.containsKey("page") ? Math.max(1, q.n("page")) : 1,
        size = q.containsKey("page_size") ? Math.clamp(q.n("page_size"), 1, 48) : 24;
    var rangesView = new ArrayList<Doc>();
    for (int i = 0; i < 4; i++) {
      var row = d("min_cents", ranges[i], "count", buckets[i]);
      if (i < 3) row.put("max_cents", ranges[i + 1]);
      rangesView.add(row);
    }
    return d(
        "items",
        hits.stream()
            .skip((long) (page - 1) * size)
            .limit(size)
            .map(h -> card(h.product, offers, h.price))
            .toList(),
        "page",
        page,
        "page_size",
        size,
        "total",
        hits.size(),
        "facets",
        d(
            "categories",
            categoryCounts.entrySet().stream()
                .map(
                    e ->
                        d(
                            "id",
                            e.getKey(),
                            "name",
                            cats.get(e.getKey()).s("name"),
                            "count",
                            e.getValue()))
                .toList(),
            "brands",
            brandCounts.entrySet().stream()
                .sorted(Map.Entry.<String, Integer>comparingByValue().reversed())
                .limit(12)
                .map(e -> d("name", e.getKey(), "count", e.getValue()))
                .toList(),
            "price_ranges",
            rangesView));
  }

  @GetMapping("/shops/{id}")
  Doc buyerShop(@PathVariable String id, @RequestAttribute(required = false) String owner) {
    return shop(id)
        .with(
            "product_count",
            assortment(true).stream().filter(p -> p.s("shop_id").equals(id)).count(),
            "coupons",
            db.list("template", "platform").stream()
                .filter(
                    t ->
                        t.s("shop_id").equals(id)
                            && !t.s("status").equals("stopped")
                            && Marketing.time(t.s("valid_to")).isAfter(java.time.Instant.now())
                            && !Marketing.time(t.s("valid_from")).isAfter(java.time.Instant.now()))
                .toList(),
            "followed",
            owner != null && db.find("follow", owner, id).isPresent());
  }

  Doc shop(String id) {
    var seed = shops.get(id);
    return db.find("shop", "catalog", id)
        .orElseGet(() -> Optional.ofNullable(seed).orElseThrow(Fault::missing));
  }

  boolean activeShop(String id) {
    return !db.find("shop", "catalog", id).map(s -> s.s("status").equals("frozen")).orElse(false);
  }

  List<Doc> allShops() {
    return List.copyOf(shopIndex().values());
  }

  Map<String, Doc> shopIndex() {
    var all = new LinkedHashMap<>(shops);
    for (var s : db.list("shop", "catalog")) all.put(s.s("id"), s);
    return all;
  }

  @GetMapping("/shops/{id}/products")
  Doc shopProducts(@PathVariable String id) {
    shop(id);
    var offers = offers();
    return items(
        assortment(true).stream()
            .filter(p -> id.equals(p.s("shop_id")))
            .map(p -> card(p, offers))
            .toList());
  }
}
