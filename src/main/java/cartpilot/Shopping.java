package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import java.util.function.Function;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/buyer/v1")
class Shopping {
  final Store db;
  final Catalog catalog;
  final Reminders reminders;

  Shopping(Store db, Catalog catalog, Reminders reminders) {
    this.db = db;
    this.catalog = catalog;
    this.reminders = reminders;
  }

  @GetMapping("/search/suggest")
  Doc suggest(@RequestParam(defaultValue = "") String q) {
    String term = q.strip().toLowerCase(Locale.ROOT);
    if (term.length() > 100) throw Fault.bad("q");
    if (term.isEmpty()) return items(List.of());
    var matches = new LinkedHashSet<String>();
    for (var p : catalog.assortment(true)) {
      for (var key : List.of("kind", "brand", "title")) {
        var word = p.s(key);
        if (word.toLowerCase(Locale.ROOT).contains(term)) matches.add(word);
        if (matches.size() == 8) return items(matches);
      }
    }
    return items(matches);
  }

  @GetMapping("/search/hot")
  Doc hot() {
    return items(
        catalog.assortment(true).stream()
            .sorted(Comparator.comparingInt((Doc p) -> p.n("sales")).reversed())
            .map(p -> p.s("kind").isEmpty() ? p.s("brand") : p.s("kind"))
            .distinct()
            .limit(8)
            .toList());
  }

  @PostMapping("/products/compare")
  Doc compare(@RequestBody Doc body) {
    if (!(body.get("spu_ids") instanceof List<?> ids) || ids.size() > 4) throw Fault.bad("spu_ids");
    var products = ids.stream().map(Object::toString).distinct().map(catalog::product).toList();
    if (products.size() < 2) throw Fault.bad("spu_ids");
    var prices = catalog.offers();
    var cards = products.stream().map(p -> catalog.card(p, prices)).toList();
    var rows = new ArrayList<Doc>();
    for (var e :
        Map.of("品牌", "brand", "店铺", "shop_name", "销量", "sales_label", "最低价（分）", "price_cents")
            .entrySet()) rows.add(compareRow(e.getKey(), cards, c -> c.s(e.getValue())));
    var attrs = new LinkedHashSet<String>();
    products.forEach(p -> attrs.addAll(p.obj("attributes").keySet()));
    for (String attr : attrs)
      rows.add(compareRow(attr, products, p -> (String) p.obj("attributes").get(attr)));
    return d("products", cards, "rows", rows);
  }

  private static Doc compareRow(String name, List<Doc> products, Function<Doc, String> value) {
    var values = products.stream().map(value).toList();
    return d("name", name, "values", values, "different", new HashSet<>(values).size() > 1);
  }

  @PostMapping("/products/{id}/views")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void view(
      @PathVariable String id,
      @RequestAttribute(required = false) String owner,
      @RequestBody(required = false) Doc body,
      @CookieValue(name = "cartpilot_visit", defaultValue = "") String cookie,
      jakarta.servlet.http.HttpServletRequest request,
      jakarta.servlet.http.HttpServletResponse response) {
    var p = catalog.product(id);
    String visitor = owner;
    if (owner == null) {
      String anonymous = cookie;
      if (!anonymous.matches("[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}")) {
        anonymous = id();
        response.addHeader(
            "Set-Cookie",
            org.springframework.http.ResponseCookie.from("cartpilot_visit", anonymous)
                .httpOnly(true)
                .secure(request.isSecure())
                .sameSite("Lax")
                .path("/api/buyer")
                .maxAge(86400)
                .build()
                .toString());
      }
      visitor = "guest-" + anonymous;
    }
    String token = visitor;
    db.write(
        () -> {
          ShopAnalytics.visit(
              db, p.s("shop_id"), token, body == null ? "direct" : body.s("source"));
          if (owner == null) return true;
          db.put(
              "history",
              owner,
              id,
              d(
                  "product_id",
                  id,
                  "at",
                  now(),
                  "shop_id",
                  p.s("shop_id"),
                  "source",
                  body == null ? "" : body.s("source")));
          var rows = recent("history", owner);
          for (var stale : rows.stream().skip(100).toList())
            db.del("history", owner, stale.s("product_id"));
          return true;
        });
  }

  List<Doc> recent(String kind, String owner) {
    return db.list(kind, owner).stream()
        .sorted(Comparator.comparing((Doc p) -> p.s("at")).reversed())
        .toList();
  }

  Doc savedProducts(String kind, String owner, int cursor) {
    var saved = recent(kind, owner);
    var prices = catalog.offers();
    int offset = Math.max(0, cursor);
    var page =
        saved.stream()
            .skip(offset)
            .limit(20)
            .map(
                s -> {
                  var card = catalog.card(catalog.catalogEntry(s.s("product_id")), prices);
                  var row =
                      d(
                          "product",
                          card,
                          "available",
                          Catalog.onSale(catalog.catalogEntry(s.s("product_id"))),
                          kind.equals("history") ? "viewed_at" : "saved_at",
                          s.s("at"));
                  if (s.containsKey("price") && s.n("price") > card.n("price_cents"))
                    row.put("price_drop_cents", s.n("price") - card.n("price_cents"));
                  return row;
                })
            .toList();
    return d(
        "items",
        page,
        "has_more",
        (long) offset + 20 < saved.size(),
        "next_cursor",
        String.valueOf((long) offset + 20));
  }

  @GetMapping("/me/history")
  Doc history(@RequestAttribute String owner, @RequestParam(defaultValue = "0") int cursor) {
    return savedProducts("history", owner, cursor);
  }

  @DeleteMapping("/me/history")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void clearHistory(@RequestAttribute String owner, @RequestBody(required = false) Doc b) {
    db.write(
        () -> {
          if (b == null || !b.containsKey("spu_ids"))
            db.sql.update("delete from records where kind='history' and owner=?", owner);
          else if (b.get("spu_ids") instanceof List<?> ids)
            ids.forEach(id -> db.del("history", owner, id.toString()));
          else throw Fault.bad("spu_ids");
          return true;
        });
  }

  @GetMapping("/me/favorites")
  Doc favorites(@RequestAttribute String owner, @RequestParam(defaultValue = "0") int cursor) {
    return savedProducts("favorite", owner, cursor);
  }

  @PutMapping("/me/favorites/{id}")
  Doc favorite(@RequestAttribute String owner, @PathVariable String id) {
    var p = catalog.product(id);
    return db.write(
        () -> {
          if (db.find("favorite", owner, id).isEmpty())
            db.put(
                "favorite",
                owner,
                id,
                d(
                    "product_id",
                    id,
                    "at",
                    now(),
                    "price",
                    catalog.card(p, catalog.offers()).n("price_cents")));
          return d("favorited", true);
        });
  }

  @DeleteMapping("/me/favorites/{id}")
  Doc unfavorite(@RequestAttribute String owner, @PathVariable String id) {
    db.del("favorite", owner, id);
    return d("favorited", false);
  }

  @PutMapping("/me/followed-shops/{id}")
  Doc follow(@RequestAttribute String owner, @PathVariable String id) {
    catalog.shop(id);
    db.put("follow", owner, id, d("shop_id", id));
    return d("followed", true);
  }

  @DeleteMapping("/me/followed-shops/{id}")
  Doc unfollow(@RequestAttribute String owner, @PathVariable String id) {
    db.del("follow", owner, id);
    return d("followed", false);
  }

  @PutMapping("/me/restock-alerts/{sku}")
  Doc restock(@RequestAttribute String owner, @PathVariable String sku) {
    return db.write(
        () -> {
          if (catalog.sku(sku).n("stock") > 0) throw Fault.conflict("商品已有库存");
          boolean subscribed =
              db.list("reminder", owner).stream()
                  .anyMatch(
                      r ->
                          sku.equals(r.s("sku_id"))
                              && r.s("kind").equals("restock")
                              && r.s("status").equals("active"));
          if (!subscribed)
            reminders.enable(
                owner,
                d(
                    "sku_id", sku, "rule", "restock", "title", "到货提醒", "effect", "有货时通知", "amount",
                    0));
          return d("subscribed", true);
        });
  }
}
