package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class Marketing {
  final Store db;
  final Catalog cat;
  final Shipping shipping;

  Marketing(Store db, Catalog cat, Shipping shipping) {
    this.db = db;
    this.cat = cat;
    this.shipping = shipping;
  }

  static Instant time(String v) {
    try {
      return Instant.parse(v);
    } catch (Exception e) {
      throw Fault.bad("时间");
    }
  }

  boolean active(Doc t) {
    return t.s("status").equals("active")
        && !time(t.s("valid_from")).isAfter(Instant.now())
        && time(t.s("valid_to")).isAfter(Instant.now());
  }

  @PostMapping("/api/merchant/v1/coupons/templates")
  Doc template(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "coupon-create",
        key,
        b,
        () -> {
          int value = b.n("value"),
              min = b.n("threshold_cents"),
              count = b.n("total"),
              limit = b.n("per_user_limit");
          if (min < 0
              || value < 1
              || count < 1
              || count > 1000000
              || limit < 1
              || limit > 10
              || !switch (b.need("kind")) {
                case "full_reduction" -> value < min;
                case "discount" -> value >= 10 && value <= 99;
                default -> false;
              }) throw Fault.bad("券规则");
          if (!time(b.need("valid_to")).isAfter(time(b.need("valid_from")))
              || !time(b.s("valid_to")).isAfter(Instant.now())) throw Fault.bad("valid_to");
          var scope = (List<?>) b.getOrDefault("product_ids", List.of());
          for (var pid : scope)
            if (!cat.product(pid.toString()).s("shop_id").equals(owner)) throw Fault.missing();
          String id = id();
          return db.put(
              "template",
              "platform",
              id,
              d(
                  "id",
                  id,
                  "issuer",
                  "shop",
                  "shop_id",
                  owner,
                  "shop_name",
                  cat.shop(owner).s("name"),
                  "title",
                  b.need("title"),
                  "kind",
                  b.s("kind"),
                  "value",
                  value,
                  "threshold_cents",
                  min,
                  "total",
                  count,
                  "claimed",
                  0,
                  "used",
                  0,
                  "remaining_ratio",
                  1,
                  "per_user_limit",
                  limit,
                  "status",
                  "active",
                  "valid_from",
                  b.s("valid_from"),
                  "valid_to",
                  b.s("valid_to"),
                  "product_ids",
                  scope));
        });
  }

  @GetMapping("/api/merchant/v1/coupons/templates")
  Doc templates(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        db.list("template", "platform").stream().filter(t -> owner.equals(t.s("shop_id"))).toList(),
        page,
        size);
  }

  @PostMapping("/api/merchant/v1/coupons/templates/{id}/stop")
  Doc stop(@RequestAttribute String owner, @PathVariable String id) {
    return db.write(
        () -> {
          var t = db.one("template", "platform", id);
          if (!owner.equals(t.s("shop_id"))) throw Fault.missing();
          return db.put("template", "platform", id, t.with("status", "stopped"));
        });
  }

  @GetMapping({"/api/buyer/v1/coupons/available", "/api/buyer/v1/coupons/center"})
  Doc center(@RequestParam(name = "shop_id", defaultValue = "") String shop) {
    return items(
        db.list("template", "platform").stream()
            .filter(t -> active(t) && (shop.isBlank() || shop.equals(t.s("shop_id"))))
            .toList());
  }

  @PostMapping("/api/buyer/v1/coupons/{id}/claims")
  Doc claim(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "claim/" + id,
        key,
        d(),
        () -> {
          var t = db.one("template", "platform", id);
          int n = t.n("claimed") + 1;
          if (!active(t)
              || n > t.n("total")
              || db.list("coupon", owner).stream()
                      .filter(c -> c.obj("template").s("id").equals(id))
                      .count()
                  >= t.n("per_user_limit")) throw Fault.conflict("券不可领取");
          db.put(
              "template",
              "platform",
              id,
              t.with("claimed", n, "remaining_ratio", 1.0 - (double) n / t.n("total")));
          String cid = id();
          changeBucket(id, LocalDate.now(ZoneId.of("Asia/Shanghai")), "claimed", 1);
          return db.put(
              "coupon",
              owner,
              cid,
              d("id", cid, "template", t, "expires_at", t.s("valid_to"), "status", "unused"));
        });
  }

  @GetMapping("/api/buyer/v1/me/coupons")
  Doc coupons(
      @RequestAttribute String owner, @RequestParam(defaultValue = "unused") String status) {
    var counts = d("unused", 0, "locked", 0, "used", 0, "expired", 0);
    var list = new ArrayList<Doc>();
    for (var c : db.list("coupon", owner)) {
      String st = c.s("status");
      if (st.equals("unused") && !time(c.s("expires_at")).isAfter(Instant.now())) st = "expired";
      counts.put(st, counts.n(st) + 1);
      if (st.equals(status)) list.add(c.with("status", st));
    }
    return items(list).with("counts", counts);
  }

  int discount(Doc coupon, Doc group) {
    if (!coupon.s("status").equals("unused")
        || !time(coupon.s("expires_at")).isAfter(Instant.now())) return 0;
    var t = coupon.obj("template");
    if (!t.s("shop_id").equals(group.obj("shop").s("id"))) return 0;
    var scope = (List<?>) t.get("product_ids");
    int sum =
        Trade.transactionCents(
            group.rows("lines").stream()
                .filter(l -> scope.isEmpty() || scope.contains(l.s("product_id")))
                .mapToLong(l -> (long) l.n("price_cents") * l.n("quantity"))
                .sum());
    if (sum < t.n("threshold_cents")) return 0;
    return t.s("kind").equals("discount")
        ? (int) ((long) sum * (100 - t.n("value")) / 100)
        : Math.min(sum, t.n("value"));
  }

  Doc initialPrice(String owner, Doc session) {
    var wallet = db.list("coupon", owner);
    var baseline = price(session, d(), wallet);
    if (wallet.isEmpty()) return baseline;
    var plan =
        CouponSelection.choose(
            baseline.rows("shops"), baseline.obj("price").n("items_cents"), wallet, 20000);
    return price(session, plan, wallet).with("coupon_search_complete", plan.get("search_complete"));
  }

  Doc price(String owner, Doc session, Doc patch) {
    return price(session, patch, db.list("coupon", owner));
  }

  private Doc price(Doc session, Doc patch, List<Doc> wallet) {
    var ss = session.rows("shops");
    var choices = patch.containsKey("shop_coupons") ? patch.obj("shop_coupons") : d();
    var remarks = patch.containsKey("remarks") ? patch.obj("remarks") : d();
    int off = 0;
    int freight = 0;
    var scopes = new HashMap<String, List<?>>();
    for (var g : ss) {
      int fee = shipping.fee(g, session.obj("address"));
      g.put("shipping_cents", fee);
      freight = Trade.transactionCents((long) freight + fee);
      var shop = g.obj("shop").s("id");
      String selected = choices.containsKey(shop) ? choices.s(shop) : g.s("selected_coupon_id");
      var available = new ArrayList<Doc>();
      int reduction = 0;
      for (var c : wallet) {
        int n = discount(c, g);
        if (n > 0) {
          available.add(
              d(
                  "id",
                  c.s("id"),
                  "title",
                  c.obj("template").s("title"),
                  "applicable",
                  true,
                  "discount_cents",
                  n));
          if (c.s("id").equals(selected)) {
            reduction = n;
            scopes.put(shop, (List<?>) c.obj("template").get("product_ids"));
          }
        }
      }
      if (!selected.isEmpty() && reduction == 0) throw Fault.conflict("所选券已失效");
      g.put("coupons", available);
      g.put("selected_coupon_id", selected);
      g.put("reduction", reduction);
      if (remarks.containsKey(shop)) {
        if (remarks.s(shop).length() > 200) throw Fault.bad("remark");
        g.put("remark", remarks.s(shop));
      }
      off = Math.addExact(off, reduction);
    }
    var price = session.obj("price");
    int base = price.n("items_cents") - off;
    String selected =
        patch.containsKey("platform_coupon_id")
            ? patch.s("platform_coupon_id")
            : session.s("selected_platform_coupon_id");
    int subsidy = 0;
    var available = new ArrayList<Doc>();
    for (var coupon : wallet) {
      int reduction = platformReduction(coupon, base, ss.size());
      if (reduction > 0) {
        available.add(
            d(
                "id",
                coupon.s("id"),
                "title",
                coupon.obj("template").s("title"),
                "discount_cents",
                reduction,
                "applicable",
                true));
        if (selected.equals(coupon.s("id"))) subsidy = reduction;
      }
    }
    if (!selected.isBlank() && subsidy == 0) throw Fault.conflict("平台券已失效");
    int remaining = subsidy, weight = base - ss.size();
    for (var group : ss) {
      int eligible = group.n("subtotal_cents") - group.n("reduction") - 1,
          share = allocate(remaining, eligible, weight);
      group.put("platform_discount_cents", share);
      group.put(
          "lines", pricedLines(group, scopes.getOrDefault(group.obj("shop").s("id"), List.of())));
      remaining -= share;
      weight -= eligible;
    }
    return session.with(
        "shops",
        ss,
        "platform_coupons",
        available,
        "selected_platform_coupon_id",
        selected,
        "price",
        price.with(
            "shop_discount_cents",
            off,
            "platform_discount_cents",
            subsidy,
            "shipping_cents",
            freight,
            "payable_cents",
            Trade.transactionCents((long) base - subsidy + freight)));
  }

  // 店铺券仅按适用商品金额分摊，再按各行扣除店铺优惠后的金额分摊平台补贴。
  static List<Doc> pricedLines(Doc group, List<?> scope) {
    var lines = group.rows("lines");
    int eligibleRemaining =
        Trade.transactionCents(
            Trade.cartTotal(
                lines.stream()
                    .filter(l -> scope.isEmpty() || scope.contains(l.s("product_id")))
                    .toList()));
    int shopRemaining = group.n("reduction"),
        platformRemaining = group.n("platform_discount_cents");
    int sellerRemaining = group.n("subtotal_cents") - shopRemaining;
    var priced = new ArrayList<Doc>();
    for (var line : lines) {
      int gross = Trade.transactionCents((long) line.n("price_cents") * line.n("quantity"));
      int eligible = scope.isEmpty() || scope.contains(line.s("product_id")) ? gross : 0;
      int shop = allocate(shopRemaining, eligible, eligibleRemaining);
      int seller = gross - shop, platform = allocate(platformRemaining, seller, sellerRemaining);
      eligibleRemaining -= eligible;
      shopRemaining -= shop;
      sellerRemaining -= seller;
      platformRemaining -= platform;
      priced.add(
          line.with(
              "shop_discount_cents",
              shop,
              "platform_discount_cents",
              platform,
              "discount_cents",
              shop + platform,
              "pay_cents",
              seller - platform));
    }
    return priced;
  }

  static int allocate(int remaining, int part, int total) {
    return total == 0 ? 0 : (int) ((long) remaining * part / total);
  }

  static int platformReduction(Doc coupon, int base, int shops) {
    var t = coupon.obj("template");
    if (!t.s("issuer").equals("platform")
        || !coupon.s("status").equals("unused")
        || !time(coupon.s("expires_at")).isAfter(Instant.now())
        || base < t.n("threshold_cents")) return 0;
    int capacity = Math.max(0, base - shops);
    if (t.s("kind").equals("full_reduction")) return Math.min(capacity, t.n("value"));
    int off = (int) ((long) base * (1000 - t.n("rate_permille")) / 1000),
        cap = t.n("max_discount_cents");
    return Math.min(capacity, cap > 0 ? Math.min(off, cap) : off);
  }

  void lockPlatform(String owner, Doc checkout, String trade) {
    String id = checkout.s("selected_platform_coupon_id");
    if (id.isEmpty()) return;
    var price = checkout.obj("price");
    var coupon = db.one("coupon", owner, id);
    int reduction =
        platformReduction(
            coupon,
            price.n("items_cents") - price.n("shop_discount_cents"),
            checkout.rows("shops").size());
    if (reduction <= 0 || price.n("platform_discount_cents") != reduction)
      throw Fault.conflict("请重新选择平台券");
    db.put(
        "coupon",
        owner,
        id,
        coupon.with("status", "locked", "trade_no", trade, "discount_cents", reduction));
  }

  List<?> lockShopCoupon(String owner, Doc g, String trade) {
    if (g.s("selected_coupon_id").isBlank()) return List.of();
    var c = db.one("coupon", owner, g.s("selected_coupon_id"));
    if (discount(c, g) != g.n("reduction")) throw Fault.conflict("所选券已失效");
    db.put(
        "coupon",
        owner,
        c.s("id"),
        c.with("status", "locked", "trade_no", trade, "discount_cents", g.n("reduction")));
    return (List<?>) c.obj("template").get("product_ids");
  }

  private void changeBucket(String template, LocalDate day, String field, long delta) {
    String date = day.toString();
    var bucket =
        db.find("coupon-day", template, date).orElse(d("date", date, "claimed", 0L, "used", 0L));
    db.put(
        "coupon-day",
        template,
        date,
        bucket.with(field, ((Number) bucket.get(field)).longValue() + delta));
  }

  void redeem(String owner, String trade) {
    for (var coupon : db.list("coupon", owner)) {
      if (!trade.equals(coupon.s("trade_no")) || !coupon.s("status").equals("locked")) continue;
      String id = coupon.obj("template").s("id");
      var template = db.one("template", "platform", id);
      long discount =
          ((Number) template.getOrDefault("discount_cents", 0)).longValue()
              + coupon.n("discount_cents");
      db.put(
          "template",
          "platform",
          id,
          template.with("used", template.n("used") + 1, "discount_cents", discount));
      db.put("coupon", owner, coupon.s("id"), coupon.with("status", "used", "used_at", now()));
      changeBucket(id, LocalDate.now(ZoneId.of("Asia/Shanghai")), "used", 1);
    }
  }

  @GetMapping("/api/merchant/v1/coupons/templates/{id}/stats")
  Doc stats(@RequestAttribute String owner, @PathVariable String id) {
    var template = db.one("template", "platform", id);
    if (!owner.equals(template.s("shop_id"))) throw Fault.missing();
    String since = LocalDate.now(ZoneId.of("Asia/Shanghai")).minusDays(29).toString();
    var days =
        db.list("coupon-day", id).stream().filter(d -> d.s("date").compareTo(since) >= 0).toList();
    int claimed = template.n("claimed"), used = template.n("used");
    return d(
        "claimed",
        claimed,
        "used",
        used,
        "use_rate",
        claimed == 0 ? 0 : (double) used / claimed,
        "discount_cents",
        template.getOrDefault("discount_cents", 0),
        "daily",
        days);
  }
}
