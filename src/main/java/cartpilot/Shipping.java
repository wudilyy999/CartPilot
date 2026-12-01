package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/merchant/v1/shop")
class Shipping {
  final Store db;
  final Catalog catalog;

  Shipping(Store db, Catalog catalog) {
    this.db = db;
    this.catalog = catalog;
  }

  static int bounded(Doc b, String name, int min, int max) {
    int n = b.n(name);
    if (n < min || n > max) throw Fault.bad(name);
    return n;
  }

  static String text(Doc b, String name, int max) {
    String s = b.need(name);
    if (s.length() > max) throw Fault.bad(name);
    return s;
  }

  Doc template(String shop, String id) {
    if (id.equals("default"))
      return d(
          "id",
          "default",
          "name",
          "默认包邮",
          "charge_by",
          "count",
          "first_unit",
          1,
          "extra_unit",
          1,
          "first_cents",
          0,
          "extra_cents",
          0,
          "excluded_regions",
          List.of());
    return db.one("shipping", shop, id);
  }

  long used(String shop, String id) {
    return catalog.assortment(false).stream()
            .filter(
                p ->
                    shop.equals(p.s("shop_id"))
                        && id.equals(p.getOrDefault("shipping_template_id", "default")))
            .count()
        + db.list("revision", "catalog").stream()
            .map(r -> r.obj("product"))
            .filter(p -> shop.equals(p.s("shop_id")) && id.equals(p.s("shipping_template_id")))
            .count();
  }

  @GetMapping("/shipping-templates")
  Doc templates(@RequestAttribute String owner) {
    var rows = new ArrayList<Doc>();
    rows.add(template(owner, "default"));
    rows.addAll(db.list("shipping", owner));
    return items(rows.stream().map(t -> t.with("used_by", used(owner, t.s("id")))).toList());
  }

  Doc saveTemplate(String owner, String id, Doc b) {
    String unit = b.need("charge_by");
    if (!Set.of("count", "weight").contains(unit)) throw Fault.bad("charge_by");
    var excluded = b.getOrDefault("excluded_regions", List.of());
    if (!(excluded instanceof List<?> list)
        || list.size() > 100
        || list.stream().anyMatch(r -> !(r instanceof String s) || s.isBlank() || s.length() > 40))
      throw Fault.bad("excluded_regions");
    var t =
        d(
            "id",
            id,
            "name",
            text(b, "name", 30),
            "charge_by",
            unit,
            "first_unit",
            bounded(b, "first_unit", 1, 100),
            "extra_unit",
            bounded(b, "extra_unit", 1, 100),
            "first_cents",
            bounded(b, "first_cents", 0, 1000000),
            "extra_cents",
            bounded(b, "extra_cents", 0, 1000000),
            "excluded_regions",
            excluded);
    if (b.get("free_threshold_cents") != null)
      t.put("free_threshold_cents", bounded(b, "free_threshold_cents", 1, 100000000));
    return db.put("shipping", owner, id, t).with("used_by", used(owner, id));
  }

  @PostMapping("/shipping-templates")
  Doc createTemplate(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(owner, "shipping-create", key, b, () -> saveTemplate(owner, id(), b));
  }

  @PutMapping("/shipping-templates/{id}")
  Doc updateTemplate(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "shipping-edit/" + id,
        key,
        b,
        () -> {
          db.one("shipping", owner, id);
          return saveTemplate(owner, id, b);
        });
  }

  @DeleteMapping("/shipping-templates/{id}")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void removeTemplate(@RequestAttribute String owner, @PathVariable String id) {
    db.write(
        () -> {
          db.one("shipping", owner, id);
          if (used(owner, id) > 0) throw Fault.conflict("模板正在使用");
          db.del("shipping", owner, id);
          return true;
        });
  }

  int fee(Doc group, Doc address) {
    String shop = group.obj("shop").s("id");
    var amounts = new HashMap<String, long[]>();
    for (var line : group.rows("lines")) {
      var p = catalog.catalogEntry(line.s("product_id"));
      String template = p.s("shipping_template_id");
      if (template.isBlank() || template.equals("default")) continue;
      var sku =
          p.rows("skus").stream()
              .filter(s -> s.s("id").equals(line.s("sku_id")))
              .findFirst()
              .orElseThrow(() -> Fault.conflict("商品规格已变更"));
      long[] totals = amounts.computeIfAbsent(template, unused -> new long[3]);
      int qty = line.n("quantity");
      totals[0] = Math.addExact(totals[0], qty);
      totals[1] =
          Math.addExact(
              totals[1],
              Math.multiplyExact(
                  (long) qty, ((Number) sku.getOrDefault("weight_g", 1000)).intValue()));
      totals[2] = Math.addExact(totals[2], Math.multiplyExact((long) qty, line.n("price_cents")));
    }
    long fee = 0;
    for (var entry : amounts.entrySet()) {
      var t = template(shop, entry.getKey());
      if (address != null
          && ((List<?>) t.get("excluded_regions"))
              .stream().anyMatch(r -> address.s("region").startsWith(r.toString())))
        throw Fault.conflict("该地址不在配送范围");
      long[] totals = entry.getValue();
      if (t.containsKey("free_threshold_cents") && totals[2] >= t.n("free_threshold_cents"))
        continue;
      long units = t.s("charge_by").equals("weight") ? Math.ceilDiv(totals[1], 1000) : totals[0];
      long extra = Math.max(0, units - t.n("first_unit"));
      fee += t.n("first_cents") + Math.ceilDiv(extra, t.n("extra_unit")) * t.n("extra_cents");
    }
    if (fee > Integer.MAX_VALUE) throw Fault.bad("运费超出限额");
    return (int) fee;
  }

  @GetMapping("/return-addresses")
  Doc addresses(@RequestAttribute String owner) {
    return items(db.list("return-address", owner));
  }

  Doc saveAddress(String shop, String id, Doc b, boolean create) {
    var rows = db.list("return-address", shop);
    if (create && rows.size() >= 10) throw Fault.conflict("最多保存十个退货地址");
    boolean makeDefault =
        rows.isEmpty()
            || Boolean.TRUE.equals(b.get("is_default"))
            || rows.stream()
                .anyMatch(a -> id.equals(a.s("id")) && Boolean.TRUE.equals(a.get("is_default")));
    if (makeDefault)
      for (var row : rows)
        if (Boolean.TRUE.equals(row.get("is_default")))
          db.put("return-address", shop, row.s("id"), row.with("is_default", false));
    return db.put(
        "return-address",
        shop,
        id,
        d(
            "id",
            id,
            "receiver",
            text(b, "receiver", 20),
            "phone",
            text(b, "phone", 20),
            "region",
            text(b, "region", 40),
            "detail",
            text(b, "detail", 80),
            "is_default",
            makeDefault));
  }

  @PostMapping("/return-addresses")
  Doc addAddress(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(owner, "return-address", key, b, () -> saveAddress(owner, id(), b, true));
  }

  @PutMapping("/return-addresses/{id}")
  Doc editAddress(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "return-address/" + id,
        key,
        b,
        () -> {
          db.one("return-address", owner, id);
          return saveAddress(owner, id, b, false);
        });
  }

  @DeleteMapping("/return-addresses/{id}")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void removeAddress(@RequestAttribute String owner, @PathVariable String id) {
    db.write(
        () -> {
          var row = db.one("return-address", owner, id);
          if (Boolean.TRUE.equals(row.get("is_default"))) throw Fault.conflict("请先更改默认地址");
          db.del("return-address", owner, id);
          return true;
        });
  }
}
