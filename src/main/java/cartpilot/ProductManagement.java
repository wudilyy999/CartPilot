package cartpilot;

import static cartpilot.Doc.*;

import java.math.BigDecimal;
import java.time.Instant;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class ProductManagement {
  final Catalog catalog;
  final Store db;
  final Shipping shipping;
  final Images images;

  ProductManagement(Catalog catalog, Store db, Shipping shipping, Images images) {
    this.catalog = catalog;
    this.db = db;
    this.shipping = shipping;
    this.images = images;
  }

  static String status(Doc p) {
    return (String) p.getOrDefault("status", "on_sale");
  }

  static int version(Doc p) {
    return ((Number) p.getOrDefault("version", 1)).intValue();
  }

  private Doc save(Doc product) {
    return db.put("product", "catalog", product.s("id"), product.with("updated_at", now()));
  }

  private Doc own(String owner, String id) {
    var p = catalog.catalogEntry(id);
    if (!owner.equals(p.s("shop_id"))) throw Fault.missing();
    return p;
  }

  private static void checkVersion(Doc p, Doc body) {
    if (body.n("version") != version(p)) throw new Fault(412, "VERSION_MISMATCH", "商品已修改，请刷新");
  }

  private static List<String> strings(Object value, int max) {
    if (!(value instanceof List<?> list) || list.size() > max) throw Fault.bad("列表");
    var result = new ArrayList<String>();
    for (var v : list) {
      if (!(v instanceof String s) || s.isBlank() || s.length() > 512) throw Fault.bad("列表项");
      result.add(s);
    }
    return result;
  }

  private Doc validated(String owner, String id, Doc input, Doc current) {
    String title = input.need("title"), category = input.need("category_id");
    var categoryRule = CategoryAdmin.index(catalog).get(category);
    if (title.length() > 60 || categoryRule == null) throw Fault.bad("名称或类目");
    String shippingId = input.need("shipping_template_id");
    var template = shipping.template(owner, shippingId);
    var imgs = strings(input.get("images"), 9);
    if (imgs.isEmpty()) throw Fault.bad("images");
    for (var img : imgs) images.requireProductImage(owner, img);
    var dims = input.rows("spec_dims");
    if (dims.size() > 4) throw Fault.bad("spec_dims");
    var combinations = new LinkedHashMap<String, List<String>>();
    for (var dim : dims)
      if (combinations.put(dim.need("name"), strings(dim.get("values"), 64)) != null)
        throw Fault.bad("规格名称重复");
    var existing = new HashSet<String>();
    if (current != null) current.rows("skus").forEach(s -> existing.add(s.s("id")));
    var seenIds = new HashSet<String>();
    var specs = new HashSet<Doc>();
    var variants = new ArrayList<Doc>();
    for (var sku : input.rows("skus")) {
      if (variants.size() >= 100) throw Fault.bad("skus");
      String skuId = sku.s("id");
      if (!skuId.isBlank() && !existing.contains(skuId)) throw Fault.bad("sku_id");
      if (skuId.isBlank()) skuId = "S-" + id();
      if (!seenIds.add(skuId)) throw Fault.bad("sku_id");
      var spec = sku.obj("spec");
      if (spec == null || !spec.keySet().equals(combinations.keySet()) || !specs.add(spec))
        throw Fault.bad("spec");
      for (var e : combinations.entrySet())
        if (!e.getValue().contains(spec.s(e.getKey()))) throw Fault.bad("spec");
      int price = sku.n("price_cents"), stock = sku.n("stock");
      if (price < 1 || price > 100000000 || stock < 0 || stock > 999999) throw Fault.bad("价格或库存");
      int weight =
          sku.containsKey("weight_g") ? Shipping.bounded(sku, "weight_g", 1, 1000000) : 1000;
      if (template.s("charge_by").equals("weight") && !sku.containsKey("weight_g"))
        throw Fault.bad("weight_g");
      variants.add(
          d(
              "id",
              skuId,
              "product_id",
              id,
              "spec",
              spec,
              "price_cents",
              price,
              "stock",
              stock,
              "weight_g",
              weight,
              "code",
              sku.s("code")));
    }
    if (variants.isEmpty()) throw Fault.bad("skus");
    var attributes = input.obj("attributes");
    if (attributes != null && attributes.values().stream().anyMatch(v -> !(v instanceof String)))
      throw Fault.bad("attributes");
    CategoryAdmin.validate(categoryRule, attributes == null ? d() : attributes);
    return d(
        "id",
        id,
        "shop_id",
        owner,
        "title",
        title,
        "category_id",
        category,
        "brand",
        input.s("brand").isEmpty() ? catalog.shop(owner).s("wordmark") : input.s("brand"),
        "subtitle",
        input.s("subtitle"),
        "description",
        input.s("description"),
        "attributes",
        attributes == null ? d() : attributes,
        "spec_dims",
        new ArrayList<>(combinations.keySet()),
        "skus",
        variants,
        "images",
        imgs,
        "image",
        imgs.getFirst(),
        "shipping_template_id",
        input.s("shipping_template_id"),
        "kind",
        "其他",
        "sales",
        current == null ? 0 : current.get("sales"),
        "review_count",
        current == null ? 0 : current.get("review_count"),
        "rating",
        current == null ? 0 : current.get("rating"),
        "highlights",
        current == null ? List.of() : current.get("highlights"),
        "data_notice",
        "商家提交的商品资料");
  }

  private Doc editView(Doc p, boolean useLiveInventory) {
    var skus = p.rows("skus");
    if (useLiveInventory) skus = skus.stream().map(s -> catalog.sku(s.s("id"))).toList();
    var variants = skus;
    return p.with(
        "skus",
        variants,
        "spec_dims",
        strings(p.get("spec_dims"), 8).stream()
            .map(
                k ->
                    d(
                        "name",
                        k,
                        "values",
                        variants.stream().map(s -> s.obj("spec").s(k)).distinct().toList()))
            .toList(),
        "images",
        p.getOrDefault("images", List.of(p.s("image"))),
        "shipping_template_id",
        p.getOrDefault("shipping_template_id", "default"),
        "status",
        status(p),
        "version",
        version(p));
  }

  private static boolean hasInventory(Doc p) {
    return !Set.of("draft", "rejected", "auditing").contains(status(p));
  }

  @PostMapping("/api/merchant/v1/products")
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "product-create",
        key,
        body,
        () -> {
          var draft =
              validated(owner, "P-" + id(), body, null).with("status", "draft", "version", 1);
          return editView(save(draft), false);
        });
  }

  @GetMapping("/api/merchant/v1/products/{id}")
  Doc edit(@RequestAttribute String owner, @PathVariable String id) {
    var p = own(owner, id);
    var response = editView(p, hasInventory(p));
    db.find("revision", "catalog", id)
        .ifPresent(
            r ->
                response.put(
                    "pending_review",
                    d(
                        "title",
                        r.obj("product").s("title"),
                        "category_id",
                        r.obj("product").s("category_id"),
                        "submitted_at",
                        r.s("submitted_at"))));
    return response;
  }

  @PutMapping("/api/merchant/v1/products/{id}")
  Doc update(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "product-edit/" + id,
        key,
        b,
        () -> {
          var p = own(owner, id);
          checkVersion(p, b);
          if (Set.of("auditing", "taken_down").contains(status(p))
              || db.find("revision", "catalog", id).isPresent()) throw Fault.conflict("当前状态不可编辑");
          var candidate = validated(owner, id, b, p);
          if (!hasInventory(p)) save(candidate.with("status", "draft", "version", version(p) + 1));
          else {
            var baseline = editView(p, true).rows("skus");
            db.put(
                "revision",
                "catalog",
                id,
                d("product", candidate, "baseline", baseline, "submitted_at", now()));
            save(p.with("version", version(p) + 1));
          }
          return edit(owner, id);
        });
  }

  @PostMapping("/api/merchant/v1/products/{id}/submit")
  Doc submit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "product-submit/" + id,
        key,
        b,
        () -> {
          var p = own(owner, id);
          checkVersion(p, b);
          if (!Set.of("draft", "rejected").contains(status(p))) throw Fault.conflict("商品不可送审");
          save(p.with("status", "auditing", "version", version(p) + 1));
          return edit(owner, id);
        });
  }

  @GetMapping("/api/merchant/v1/categories")
  Doc categories() {
    return items(CategoryAdmin.index(catalog).values());
  }

  Doc summary(Doc p, Map<String, Doc> inventory, Map<String, Doc> shops, Map<String, Doc> cats) {
    int min = Integer.MAX_VALUE, max = 0;
    long stocks = 0;
    for (var sku : p.rows("skus")) {
      var s = hasInventory(p) ? inventory.getOrDefault(sku.s("id"), sku) : sku;
      min = Math.min(min, s.n("price_cents"));
      max = Math.max(max, s.n("price_cents"));
      stocks += s.n("stock");
    }
    return d(
        "id",
        p.s("id"),
        "spu_id",
        p.s("id"),
        "shop_id",
        p.s("shop_id"),
        "shop_name",
        shops.get(p.s("shop_id")).s("name"),
        "title",
        p.s("title"),
        "image",
        p.s("image"),
        "category",
        cats.get(p.s("category_id")).s("name"),
        "min_price_cents",
        min,
        "max_price_cents",
        max,
        "price_range",
        BigDecimal.valueOf(min, 2) + " – " + BigDecimal.valueOf(max, 2),
        "stock",
        stocks,
        "reason",
        p.s("reason"),
        "sku_count",
        p.rows("skus").size(),
        "status",
        status(p),
        "version",
        version(p),
        "sales",
        p.get("sales"),
        "updated_at",
        p.getOrDefault("updated_at", "2026-08-01T00:00:00Z"));
  }

  Doc list(String owner, String status, String q, int page, int size) {
    var stock = catalog.inventorySnapshot();
    var shops = catalog.shopIndex();
    var categories = CategoryAdmin.index(catalog);
    var mine =
        catalog.assortment(false).stream()
            .filter(p -> owner.isBlank() || owner.equals(p.s("shop_id")))
            .toList();
    var counts = d();
    mine.forEach(p -> counts.merge(status(p), 1, (a, b) -> (int) a + 1));
    return Backoffice.page(
            mine.stream()
                .filter(
                    p ->
                        (status.isBlank() || status.equals(status(p)))
                            && (q.isEmpty() || p.s("title").contains(q) || p.s("id").equals(q)))
                .sorted(Comparator.comparing((Doc p) -> p.s("updated_at")).reversed())
                .map(p -> summary(p, stock, shops, categories))
                .toList(),
            page,
            size)
        .with("counts", counts);
  }

  @GetMapping("/api/merchant/v1/products")
  Doc mine(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size) {
    return list(owner, status, q, page, size);
  }

  @GetMapping("/api/admin/v1/products")
  Doc all(
      @RequestParam(name = "shop_id", defaultValue = "") String shop,
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size) {
    return list(shop, status, q, page, size).with("shops", catalog.allShops());
  }

  @GetMapping("/api/admin/v1/products/{id}/audit")
  Doc audit(@PathVariable String id) {
    var p = catalog.catalogEntry(id);
    var result =
        editView(p, hasInventory(p)).with("spu_id", id, "version", String.valueOf(version(p)));
    db.find("revision", "catalog", id)
        .ifPresent(
            r ->
                result.put(
                    "revision",
                    editView(r.obj("product"), false)
                        .with(
                            "submitted_at_ms",
                            Instant.parse(r.s("submitted_at")).toEpochMilli(),
                            "sku_specs",
                            null)));
    return result;
  }

  @GetMapping("/api/admin/v1/products/audit-queue")
  Doc queue(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    var stock = catalog.inventorySnapshot();
    var shops = catalog.shopIndex();
    var categories = CategoryAdmin.index(catalog);
    var rows = new ArrayList<Doc>();
    for (var p : db.list("product", "catalog")) {
      var rev = db.find("revision", "catalog", p.s("id"));
      if (status(p).equals("auditing") || rev.isPresent())
        rows.add(
            summary(rev.map(r -> r.obj("product")).orElse(p), stock, shops, categories)
                .with(
                    "audit_kind",
                    rev.isPresent() ? "revision" : "new",
                    "version",
                    String.valueOf(version(p)),
                    "updated_at",
                    p.s("updated_at")));
    }
    return Backoffice.page(rows, page, size);
  }

  void install(Doc next, List<Doc> baseline) {
    var old = new HashMap<String, Doc>();
    baseline.forEach(s -> old.put(s.s("id"), s));
    for (var s : next.rows("skus")) {
      String id = s.s("id");
      var prev = old.get(id);
      if (prev == null)
        db.sql.update(
            "insert into inventory(sku,price,stock) values(?,?,?)",
            id,
            s.n("price_cents"),
            s.n("stock"));
      else {
        var live = catalog.sku(id);
        int price = approvedValue(prev, live, s, "price_cents"),
            stock = approvedValue(prev, live, s, "stock");
        db.sql.update("update inventory set price=?,stock=? where sku=?", price, stock, id);
      }
      db.put("sku", "catalog", id, s.with("product_id", next.s("id")));
    }
  }

  static int approvedValue(Doc before, Doc live, Doc desired, String field) {
    int previous = before.n(field);
    if (previous == desired.n(field)) return live.n(field);
    if (previous != live.n(field)) throw Fault.conflict("审核期间价格或库存已变化");
    return desired.n(field);
  }

  Doc decide(String id, String verdict, String reason, String expected, Long revisionTime) {
    var p = catalog.catalogEntry(id);
    if (expected == null || !expected.equals(String.valueOf(version(p))))
      throw new Fault(412, "VERSION_MISMATCH", "审核版本已变化");
    var revision = db.find("revision", "catalog", id);
    if (revision.isEmpty() && !status(p).equals("auditing")) throw Fault.conflict("商品当前未送审");
    if (revision.isPresent()
        && (revisionTime == null
            || revisionTime != Instant.parse(revision.get().s("submitted_at")).toEpochMilli()))
      throw Fault.conflict("修改稿已变化");
    var approved = verdict.equals("approve");
    if (!approved && (!verdict.equals("reject") || reason.isBlank())) throw Fault.bad("审核决定或原因");
    var next = revision.map(r -> r.obj("product")).orElse(p);
    if (approved) install(next, revision.map(r -> r.rows("baseline")).orElse(List.of()));
    var saved = approved ? next : p;
    String state = revision.isPresent() ? status(p) : (approved ? "in_warehouse" : "rejected");
    save(
        saved.with(
            "status", state, "version", version(p) + 1, "reject_reason", approved ? "" : reason));
    db.del("revision", "catalog", id);
    return d("spu_id", id, "ok", true);
  }

  @PostMapping("/api/admin/v1/products/{id}/audit")
  Doc decideOne(
      @PathVariable String id, @RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "product-audit/" + id,
        key,
        b,
        () ->
            decide(
                id,
                b.s("decision"),
                b.s("reason") + b.s("note"),
                b.s("version"),
                b.get("revision_submitted_at_ms") instanceof Number n ? n.longValue() : null));
  }

  @PostMapping("/api/admin/v1/products/audit")
  Doc batchAudit(@RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    var ids = strings(b.get("spu_ids"), 50);
    if (ids.isEmpty() || b.obj("versions") == null) throw Fault.bad("versions");
    return db.once(
        "ops",
        "product-audit",
        key,
        b,
        () -> {
          var results = new ArrayList<Doc>();
          for (String id : ids) {
            var times = b.obj("revision_submitted_at_ms");
            Object stamp = times == null ? null : times.get(id);
            results.add(
                decide(
                    id,
                    b.s("decision"),
                    b.s("reason") + b.s("note") + b.s("template"),
                    b.obj("versions").s(id),
                    stamp instanceof Number n ? n.longValue() : null));
          }
          return d("results", results);
        });
  }

  @GetMapping("/api/merchant/v1/products/skus")
  Doc selectedSkus(@RequestAttribute String owner, @RequestParam String ids) {
    var productIds = new LinkedHashSet<>(Arrays.asList(ids.split(",", -1)));
    if (productIds.size() > 200 || productIds.contains("")) throw Fault.bad("ids");
    var inventory = catalog.inventorySnapshot();
    var result = new ArrayList<Doc>();
    for (String id : productIds) {
      var product = own(owner, id);
      for (var sku : product.rows("skus")) {
        var current = inventory.getOrDefault(sku.s("id"), sku);
        result.add(
            d(
                "sku_id",
                sku.s("id"),
                "product_id",
                id,
                "title",
                product.s("title"),
                "spec_label",
                String.join(
                    " / ", sku.obj("spec").values().stream().map(Object::toString).toList()),
                "price_cents",
                current.n("price_cents")));
      }
    }
    return items(result);
  }

  // 调用方在幂等写事务内执行。人工批量改价与已批准的助手提案共用版本和流水。
  void changePrice(String shop, String id, int price, Doc proposal) {
    var sku = catalog.sku(id);
    var product = own(shop, sku.s("product_id"));
    if (product.rows("skus").stream().noneMatch(row -> id.equals(row.s("id"))))
      throw Fault.missing();
    int before = sku.n("price_cents");
    if (proposal != null
        && (before != proposal.n("before_price")
            || proposal.containsKey("product_version_at_preview")
                && version(product) != proposal.n("product_version_at_preview")))
      throw Fault.conflict("商品已变化，请重新生成改价提案");
    if (price == before) return;
    db.sql.update("update inventory set price=? where sku=?", price, id);
    save(product.with("version", version(product) + 1));
    var entry =
        d(
            "sku_id",
            id,
            "before",
            before,
            "after",
            price,
            "at",
            now(),
            "source",
            proposal == null ? "merchant" : "assistant");
    if (proposal != null) entry.put("proposal_id", proposal.s("id"));
    db.put("price-log", shop, id(), entry);
  }

  @PostMapping("/api/merchant/v1/products/batch/price")
  Doc batchPrice(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    var changes = body.rows("items");
    if (changes.isEmpty() || changes.size() > 500) throw Fault.bad("items");
    return db.once(
        owner,
        "product-prices",
        key,
        body,
        () -> {
          var results = new ArrayList<Doc>();
          for (var change : changes) {
            String id = change.s("sku_id");
            try {
              changePrice(owner, id, Shipping.bounded(change, "price_cents", 1, 100000000), null);
              results.add(d("id", id, "ok", true));
            } catch (Fault e) {
              results.add(d("id", id, "ok", false, "code", e.code, "message", e.getMessage()));
            }
          }
          return d("results", results);
        });
  }

  @PostMapping("/api/admin/v1/products/{id}/{action:takedown|restore}")
  Doc moderate(
      @RequestAttribute String owner,
      @PathVariable String id,
      @PathVariable String action,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "moderate/" + action + "/" + id,
        key,
        body,
        () -> {
          String reason = Shipping.text(body, "reason", 500);
          var p = catalog.catalogEntry(id);
          boolean down = "takedown".equals(action);
          if (!status(p).equals(down ? "on_sale" : "taken_down")) throw Fault.conflict("商品状态已变化");
          String target = down ? "taken_down" : "on_sale";
          save(p.with("status", target, "reason", reason, "version", version(p) + 1));
          db.put(
              "moderation-log",
              id,
              id(),
              d("actor", owner, "action", action, "reason", reason, "at", now()));
          return d("spu_id", id, "status", target);
        });
  }

  @PostMapping("/api/merchant/v1/products/batch/{action:on-shelf|off-shelf}")
  Doc shelf(
      @RequestAttribute String owner,
      @PathVariable String action,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "product-" + action,
        key,
        b,
        () -> {
          var ids = strings(b.get("ids"), 200);
          if (ids.isEmpty()) throw Fault.bad("ids");
          var results = new ArrayList<Doc>();
          for (String id : ids) {
            var p = own(owner, id);
            boolean up = action.equals("on-shelf");
            String target = up ? "on_sale" : "in_warehouse";
            if (!status(p).equals(target)) {
              if (!status(p).equals(up ? "in_warehouse" : "on_sale"))
                throw Fault.conflict("商品状态不允许上下架");
              if (up
                  && p.rows("skus").stream().noneMatch(s -> catalog.sku(s.s("id")).n("stock") > 0))
                throw Fault.conflict("库存不足");
              save(p.with("status", target, "version", version(p) + 1));
            }
            results.add(d("id", id, "ok", true));
          }
          return d("results", results);
        });
  }
}
