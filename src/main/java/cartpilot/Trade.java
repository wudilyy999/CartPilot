package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import java.util.stream.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/buyer/v1")
class Trade {
  final Store db;
  final Catalog cat;
  final Marketing marketing;

  Trade(Store db, Catalog cat, Marketing marketing) {
    this.db = db;
    this.cat = cat;
    this.marketing = marketing;
  }

  Doc line(String sku, int qty, boolean selected) {
    var s = cat.sku(sku);
    if (qty < 1 || qty > 99) throw Fault.bad("quantity");
    var p = cat.catalogEntry(s.s("product_id"));
    boolean sellable = cat.sellableSku(p, sku);
    return d(
        "sku_id",
        sku,
        "quantity",
        qty,
        "selected",
        selected,
        "shop_id",
        p.s("shop_id"),
        "product_id",
        p.s("id"),
        "title",
        p.s("title"),
        "image",
        p.s("image"),
        "spec_label",
        String.join(" / ", s.obj("spec").values().stream().map(Object::toString).toList()),
        "price_cents",
        s.n("price_cents"),
        "max_quantity",
        sellable ? s.n("purchase_limit") : 0,
        "sellable",
        sellable,
        "stock_state",
        s.s("stock_state"),
        "discount_cents",
        0);
  }

  // 购物车可跨次结算。展示时使用长整型，创建报价和交易时核对单笔金额上限。
  static long cartTotal(List<Doc> lines) {
    return lines.stream().mapToLong(l -> (long) l.n("price_cents") * l.n("quantity")).sum();
  }

  static int transactionCents(long cents) {
    if (cents < 0 || cents > Integer.MAX_VALUE)
      throw new Fault(422, "AMOUNT_LIMIT", "单笔金额超出限额，请减少数量或分开结算");
    return (int) cents;
  }

  int total(List<Doc> lines) {
    return transactionCents(cartTotal(lines));
  }

  Doc price(List<Doc> lines) {
    return price(total(lines));
  }

  private Doc price(long n) {
    return d(
        "items_cents",
        n,
        "payable_cents",
        n,
        "shop_discount_cents",
        0,
        "platform_discount_cents",
        0,
        "shipping_cents",
        0);
  }

  List<Doc> groups(List<Doc> lines) {
    return lines.stream()
        .collect(
            Collectors.groupingBy(l -> l.s("shop_id"), LinkedHashMap::new, Collectors.toList()))
        .entrySet()
        .stream()
        .map(
            e ->
                d(
                    "shop",
                    cat.shop(e.getKey()),
                    "lines",
                    e.getValue(),
                    "shipping_cents",
                    0,
                    "coupons",
                    List.of(),
                    "subtotal_cents",
                    cartTotal(e.getValue())))
        .toList();
  }

  List<Doc> cartLines(String owner) {
    return db.list("cart", owner).stream()
        .map(l -> line(l.s("sku_id"), l.n("quantity"), Boolean.TRUE.equals(l.get("selected"))))
        .toList();
  }

  @GetMapping("/cart")
  Doc cart(@RequestAttribute String owner) {
    var lines = cartLines(owner);
    var valid = lines.stream().filter(l -> l.n("max_quantity") >= l.n("quantity")).toList();
    var selected = valid.stream().filter(l -> Boolean.TRUE.equals(l.get("selected"))).toList();
    return d(
        "groups",
        groups(valid),
        "invalid",
        lines.stream()
            .filter(l -> !valid.contains(l))
            .map(
                l ->
                    l.with(
                        "invalid_reason",
                        Boolean.FALSE.equals(l.get("sellable")) ? "off_shelf" : "out_of_stock"))
            .toList(),
        "summary",
        price(cartTotal(selected))
            .with("selected_count", selected.stream().mapToInt(l -> l.n("quantity")).sum()));
  }

  @DeleteMapping("/cart/invalid")
  Doc clearInvalid(@RequestAttribute String owner) {
    return db.write(
        () -> {
          for (var l : cart(owner).rows("invalid")) db.del("cart", owner, l.s("sku_id"));
          return cart(owner);
        });
  }

  @GetMapping("/cart/count")
  Doc count(@RequestAttribute String owner) {
    return d("count", db.list("cart", owner).stream().mapToInt(l -> l.n("quantity")).sum());
  }

  Doc add(String owner, String sku, int qty) {
    if (qty < 1 || qty > 99) throw Fault.bad("quantity");
    var old = db.find("cart", owner, sku);
    int next = qty + old.map(l -> l.n("quantity")).orElse(0);
    var l = line(sku, next, true);
    if (next > l.n("max_quantity")) throw Fault.conflict("库存不足");
    db.put("cart", owner, sku, l);
    return count(owner).with("quantity", next);
  }

  @PostMapping("/cart/items")
  Doc add(
      @RequestAttribute String owner,
      @RequestHeader("Idempotency-Key") String key,
      @RequestBody Doc b) {
    return db.once(owner, "cart/add", key, b, () -> add(owner, b.need("sku_id"), b.n("quantity")));
  }

  @PatchMapping("/cart/items/{sku}")
  Doc patch(@RequestAttribute String owner, @PathVariable String sku, @RequestBody Doc b) {
    return db.write(
        () -> {
          var l = db.one("cart", owner, sku);
          String dest = b.s("sku_id").isEmpty() ? sku : b.s("sku_id");
          var n =
              line(
                  dest,
                  b.containsKey("quantity") ? b.n("quantity") : l.n("quantity"),
                  (boolean) b.getOrDefault("selected", l.get("selected")));
          if (n.n("quantity") > n.n("max_quantity")) throw Fault.conflict("库存不足");
          if (!dest.equals(sku)
              && (!l.s("product_id").equals(n.s("product_id"))
                  || db.find("cart", owner, dest).isPresent())) throw Fault.conflict("规格冲突");
          db.del("cart", owner, sku);
          db.put("cart", owner, dest, n);
          return cart(owner);
        });
  }

  @PostMapping("/cart/select")
  Doc select(@RequestAttribute String owner, @RequestBody Doc b) {
    return db.write(
        () -> {
          for (var l : cartLines(owner))
            if (b.s("shop_id").isBlank() || b.s("shop_id").equals(l.s("shop_id")))
              db.put(
                  "cart",
                  owner,
                  l.s("sku_id"),
                  l.with("selected", Boolean.TRUE.equals(b.get("selected"))));
          return cart(owner);
        });
  }

  @DeleteMapping("/cart/items")
  Doc remove(@RequestAttribute String owner, @RequestBody Doc b) {
    return db.write(
        () -> {
          for (var sku : (List<?>) b.getOrDefault("sku_ids", List.of()))
            db.del("cart", owner, sku.toString());
          return cart(owner);
        });
  }

  @GetMapping("/me/addresses")
  Doc addresses(@RequestAttribute String owner) {
    return items(db.list("address", owner)).with("limit", 20);
  }

  @PostMapping("/me/addresses")
  Doc address(@RequestAttribute String owner, @RequestBody Doc b) {
    return saveAddress(owner, id(), b);
  }

  @PutMapping("/me/addresses/{id}")
  Doc editAddress(@RequestAttribute String owner, @PathVariable String id, @RequestBody Doc b) {
    db.one("address", owner, id);
    return saveAddress(owner, id, b);
  }

  Doc saveAddress(String owner, String id, Doc b) {
    return db.write(
        () -> {
          var all = db.list("address", owner);
          boolean def = all.isEmpty() || Boolean.TRUE.equals(b.get("is_default"));
          if (all.size() >= 20 && db.find("address", owner, id).isEmpty())
            throw Fault.conflict("地址已满");
          if (def)
            for (var a : all) db.put("address", owner, a.s("id"), a.with("is_default", false));
          String ph = b.s("phone");
          if (!ph.isBlank() && !ph.matches("1[0-9]{10}")) throw Fault.bad("phone");
          var contact =
              ph.isBlank()
                  ? db.find("address-phone", owner, id).or(() -> db.find("phone", owner, owner))
                  : Optional.of(d("phone", ph));
          contact.ifPresent(value -> db.put("address-phone", owner, id, value));
          String mask =
              contact
                  .map(v -> v.s("phone"))
                  .filter(v -> v.matches("1[0-9]{10}"))
                  .map(v -> v.substring(0, 3) + "****" + v.substring(7))
                  .orElseGet(() -> db.one("profile", owner, owner).s("phone_masked"));
          return db.put(
              "address",
              owner,
              id,
              d(
                  "id",
                  id,
                  "receiver",
                  b.need("receiver"),
                  "phone_masked",
                  mask,
                  "region",
                  b.need("region"),
                  "detail",
                  b.need("detail"),
                  "is_default",
                  def));
        });
  }

  @DeleteMapping("/me/addresses/{id}")
  void delAddress(@RequestAttribute String owner, @PathVariable String id) {
    db.write(
        () -> {
          db.del("address", owner, id);
          db.del("address-phone", owner, id);
          return null;
        });
  }

  static final int MAX_CHECKOUT_ITEMS = 50;

  List<Doc> requested(Doc b) {
    if (!(b.get("items") instanceof List<?> items)
        || items.isEmpty()
        || items.size() > MAX_CHECKOUT_ITEMS) throw Fault.bad("items");
    var unique = new LinkedHashMap<String, Integer>();
    for (var item : items) {
      if (!(item instanceof Map<?, ?>)) throw Fault.bad("items");
      var row = Doc.JSON.convertValue(item, Doc.class);
      String sku = row.need("sku_id");
      int qty = row.n("quantity");
      if (qty < 1 || qty > 99 || unique.putIfAbsent(sku, qty) != null) throw Fault.bad("items");
    }
    return unique.entrySet().stream().map(e -> line(e.getKey(), e.getValue(), true)).toList();
  }

  void checkAvailability(List<Doc> lines) {
    if (lines.isEmpty() || lines.size() > MAX_CHECKOUT_ITEMS) throw Fault.bad("items");
    for (var line : lines)
      if (line.n("quantity") > line.n("max_quantity")) throw Fault.conflict("商品已下架或库存不足");
  }

  @PostMapping("/pricing/quote")
  Doc quote(@RequestAttribute String owner, @RequestBody Doc b) {
    var lines = requested(b);
    checkAvailability(lines);
    var quoted = marketing.initialPrice(owner, d("shops", groups(lines), "price", price(lines)));
    var p = quoted.obj("price");
    return d("price", p, "after_coupon_cents", p.n("payable_cents") - p.n("shipping_cents"));
  }

  @PostMapping("/checkout/sessions")
  Doc checkout(
      @RequestAttribute String owner,
      @RequestHeader("Idempotency-Key") String key,
      @RequestBody Doc b) {
    return db.once(
        owner,
        "checkout",
        key,
        b,
        () -> {
          boolean cart = b.need("source").equals("cart");
          if (!cart && !b.s("source").equals("buy_now")) throw Fault.bad("source");
          var lines =
              cart
                  ? cartLines(owner).stream()
                      .filter(l -> Boolean.TRUE.equals(l.get("selected")))
                      .toList()
                  : requested(b);
          checkAvailability(lines);
          String id = id();
          var session =
              d(
                  "id",
                  id,
                  "source",
                  b.s("source"),
                  "version",
                  "1",
                  "expires_at",
                  Instant.now().plusSeconds(900).toString(),
                  "shops",
                  groups(lines),
                  "price",
                  price(lines),
                  "platform_coupons",
                  List.of(),
                  "warnings",
                  List.of());
          db.list("address", owner).stream()
              .filter(a -> Boolean.TRUE.equals(a.get("is_default")))
              .findFirst()
              .ifPresent(a -> attachAddress(owner, session, a));
          return db.put("checkout", owner, id, marketing.initialPrice(owner, session));
        });
  }

  @GetMapping("/checkout/sessions/{id}")
  Doc getCheckout(@RequestAttribute String owner, @PathVariable String id) {
    return db.one("checkout", owner, id);
  }

  @PatchMapping("/checkout/sessions/{id}")
  Doc changeCheckout(@RequestAttribute String owner, @PathVariable String id, @RequestBody Doc b) {
    return db.write(
        () -> {
          var s = getCheckout(owner, id);
          check(s, b);
          if (b.containsKey("address_id"))
            attachAddress(owner, s, db.one("address", owner, b.need("address_id")));
          return db.put(
              "checkout",
              owner,
              id,
              marketing.price(owner, s, b).with("version", String.valueOf(s.n("version") + 1)));
        });
  }

  void attachAddress(String owner, Doc checkout, Doc address) {
    checkout.put("address", address);
    String sessionId = checkout.s("id");
    var contact = db.find("address-phone", owner, address.s("id"));
    if (contact.isPresent()) db.put("checkout-phone", owner, sessionId, contact.get());
    else db.del("checkout-phone", owner, sessionId);
  }

  void check(Doc s, Doc b) {
    if (!s.s("version").equals(b.s("version"))
        || Instant.parse(s.s("expires_at")).isBefore(Instant.now())
        || s.containsKey("trade_no")) throw Fault.conflict("结算会话已变更或过期");
  }

  @PostMapping("/orders")
  Doc order(
      @RequestAttribute String owner,
      @RequestHeader("Idempotency-Key") String key,
      @RequestBody Doc b) {
    return db.once(
        owner,
        "order",
        key,
        b,
        () -> {
          var s = getCheckout(owner, b.need("checkout_session_id"));
          check(s, b);
          if (!s.containsKey("address")) throw Fault.bad("address_id");
          String trade = id(), deadline = Instant.now().plusSeconds(900).toString();
          var orders = new ArrayList<Doc>();
          marketing.lockPlatform(owner, s, trade);
          var categories = CategoryAdmin.index(cat);
          for (var g : s.rows("shops")) {
            if (g.n("shipping_cents") != marketing.shipping.fee(g, s.obj("address")))
              throw Fault.conflict("运费已变化，请重新结算");
            var scope = marketing.lockShopCoupon(owner, g, trade);
            int platform = g.n("platform_discount_cents");
            String no = id();
            var lines = new ArrayList<Doc>();
            for (var l : Marketing.pricedLines(g, scope)) {
              var product = cat.catalogEntry(l.s("product_id"));
              int rate = categories.get(product.s("category_id")).n("commission_rate_bp");
              if (!cat.sellableSku(product, l.s("sku_id"))) throw Fault.conflict("商品已下架");
              if (!s.s("source").equals("flash")
                  && db.sql.update(
                          "update inventory set stock=stock-? where sku=? and price=? and stock>=?",
                          l.n("quantity"),
                          l.s("sku_id"),
                          l.n("price_cents"),
                          l.n("quantity"))
                      != 1) throw Fault.conflict("价格或库存已变更");
              if (!s.s("source").equals("flash"))
                StockLedger.append(
                    db, l.s("sku_id"), trade, "reserve", -l.n("quantity"), l.n("quantity"), 0);
              int gross = total(List.of(l));
              lines.add(
                  l.with(
                      "id",
                      id(),
                      "commission_rate_bp",
                      rate,
                      "commission_cents",
                      CategoryAdmin.fee(gross - l.n("shop_discount_cents"), rate),
                      "refundable",
                      false,
                      "reviewed",
                      false));
              if (s.s("source").equals("cart")) db.del("cart", owner, l.s("sku_id"));
            }
            var shop = g.obj("shop");
            int commission = lines.stream().mapToInt(l -> l.n("commission_cents")).sum();
            var o =
                d(
                    "order_no",
                    no,
                    "subsidy_original_cents",
                    platform,
                    "subsidy_cents",
                    platform,
                    "commission_original_cents",
                    commission,
                    "commission_cents",
                    commission,
                    "settlement_policy",
                    "cycle",
                    "trade_no",
                    trade,
                    "shop",
                    shop,
                    "status",
                    "pending_payment",
                    "aftersale",
                    "none",
                    "lines",
                    lines,
                    "pay_cents",
                    Math.addExact(
                        total(lines) - g.n("reduction") - platform, g.n("shipping_cents")),
                    "created_at",
                    now(),
                    "pay_deadline",
                    deadline,
                    "actions",
                    List.of("pay", "cancel"),
                    "address",
                    s.obj("address"),
                    "price",
                    price(lines)
                        .with(
                            "shipping_cents",
                            g.n("shipping_cents"),
                            "shop_discount_cents",
                            g.n("reduction"),
                            "platform_discount_cents",
                            platform,
                            "payable_cents",
                            Math.addExact(
                                total(lines) - g.n("reduction") - platform, g.n("shipping_cents"))),
                    "remark",
                    g.s("remark"),
                    "discounts",
                    List.of(),
                    "timeline",
                    List.of(d("status", "pending_payment", "time", now())));
            db.put("order", owner, no, o);
            db.find("checkout-phone", owner, s.s("id"))
                .ifPresent(contact -> db.put("order-phone", owner, no, contact));
            db.put("order-owner", shop.s("id"), no, d("owner", owner, "order_no", no));
            orders.add(
                d(
                    "order_no",
                    no,
                    "shop_name",
                    shop.s("name"),
                    "pay_cents",
                    Math.addExact(
                        total(lines) - g.n("reduction") - platform, g.n("shipping_cents"))));
          }
          var t =
              d(
                  "trade_no",
                  trade,
                  "orders",
                  orders,
                  "pay_amount_cents",
                  s.obj("price").n("payable_cents"),
                  "pay_cents",
                  s.obj("price").n("payable_cents"),
                  "pay_deadline",
                  deadline,
                  "status",
                  "pending_payment");
          db.del("checkout-phone", owner, s.s("id"));
          db.put("checkout", owner, s.s("id"), s.with("trade_no", trade));
          CommerceDeadlines.add(db, "pay", owner, trade, Instant.parse(deadline));
          return db.put("trade", owner, trade, t);
        });
  }

  @GetMapping("/orders/by-request/{key}")
  Doc lookup(@RequestAttribute String owner, @PathVariable String key) {
    return db.find("receipt", owner, key)
        .filter(p -> p.s("route").equals("order"))
        .map(p -> d("status", "created", "trade", p.get("result")))
        .orElse(d("status", "not_found"));
  }

  @GetMapping("/orders")
  Doc orders(@RequestAttribute String owner, @RequestParam(defaultValue = "") String status) {
    var entries = new LinkedHashMap<String, List<Doc>>();
    for (var o : db.list("order", owner))
      if (!Boolean.TRUE.equals(o.get("hidden"))
          && (status.isBlank()
              || status.equals("all")
              || o.s("status").equals(status)
              || (status.equals("to_review")
                  && o.s("status").equals("completed")
                  && o.rows("lines").stream()
                      .anyMatch(l -> !Boolean.TRUE.equals(l.get("reviewed"))))
              || (status.equals("aftersale") && !o.s("aftersale").equals("none")))) {
        String k = o.s("status").equals("pending_payment") ? o.s("trade_no") : o.s("order_no");
        entries.computeIfAbsent(k, unused -> new ArrayList<>()).add(o);
      }
    return items(
        entries.entrySet().stream()
            .map(
                e -> {
                  var os = e.getValue();
                  var o = os.getFirst();
                  return d(
                      "key",
                      e.getKey(),
                      "trade_no",
                      o.s("trade_no"),
                      "merged",
                      o.s("status").equals("pending_payment"),
                      "pay_cents",
                      os.stream().mapToLong(v -> v.n("pay_cents")).sum(),
                      "pay_deadline",
                      o.s("pay_deadline"),
                      "orders",
                      os);
                })
            .toList());
  }

  @GetMapping("/orders/{no}")
  Doc buyerOrder(@RequestAttribute String owner, @PathVariable String no) {
    var o = one(owner, no);
    if (Boolean.TRUE.equals(o.get("hidden"))) throw Fault.missing();
    var lines = o.rows("lines");
    if (o.s("status").equals("completed")) {
      Set<String> claimed = new HashSet<>();
      for (var claim : db.list("review-claim", owner))
        if (no.equals(claim.s("order_no"))) claimed.add(claim.s("order_item_id"));
      for (var line : lines) if (claimed.contains(line.s("id"))) line.put("reviewed", true);
    }
    var result = o.with("lines", lines);
    db.find("logistics-watch", owner, no)
        .flatMap(w -> db.find("reminder", owner, w.s("reminder_id")))
        .ifPresent(
            r ->
                result.put(
                    "logistics_follow",
                    d(
                        "id",
                        r.s("id"),
                        "status",
                        r.s("status"),
                        "trigger_count",
                        r.n("trigger_count"))));
    return result;
  }

  Doc one(String owner, String no) {
    return db.one("order", owner, no);
  }

  @GetMapping("/trades/{no}/cashier")
  Doc cashier(@RequestAttribute String owner, @PathVariable String no) {
    return db.one("trade", owner, no)
        .with(
            "channels",
            List.of(d("id", "mockpay_wallet", "label", "本地模拟钱包", "description", "仅演示，不扣款")));
  }

  @PostMapping("/trades/{no}/payments")
  Doc pay(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "pay/" + no,
        key,
        b,
        () -> {
          if (!b.s("channel").equals("mockpay_wallet")) throw Fault.bad("channel");
          var t = db.one("trade", owner, no);
          if (!t.s("status").equals("pending_payment")
              || Instant.parse(t.s("pay_deadline")).isBefore(Instant.now()))
            throw Fault.conflict("交易不可付款");
          for (var brief : t.rows("orders")) {
            var o = one(owner, brief.s("order_no"));
            MerchantEvents.append(db, o.obj("shop").s("id"), "new_order", o.s("order_no"));
            var lines = o.rows("lines");
            lines.forEach(l -> l.put("refundable", l.n("pay_cents") > 0));
            for (var line : lines)
              StockLedger.append(
                  db, line.s("sku_id"), no, "paid", 0, -line.n("quantity"), line.n("quantity"));
            var timeline = o.rows("timeline");
            timeline.add(d("status", "paid", "time", now()));
            db.put(
                "order",
                owner,
                o.s("order_no"),
                o.with(
                    "status",
                    "paid",
                    "paid_at",
                    now(),
                    "ship_deadline",
                    Instant.now().plus(Duration.ofHours(48)).toString(),
                    "actions",
                    List.of("remind", "aftersale"),
                    "timeline",
                    timeline,
                    "lines",
                    lines));
          }
          CommerceDeadlines.remove(db, "pay", owner, no);
          marketing.redeem(owner, no);
          String payment = id(), paidAt = now();
          String channel = b.s("channel"), transaction = "SIM-" + id();
          db.put(
              "payment-posting",
              "platform",
              payment,
              d(
                  "trade_no",
                  no,
                  "channel",
                  channel,
                  "amount_cents",
                  t.rows("orders").stream().mapToInt(order -> order.n("pay_cents")).sum()));
          db.put(
              "trade",
              owner,
              no,
              t.with(
                  "status",
                  "paid",
                  "payment_no",
                  payment,
                  "channel_txn_no",
                  transaction,
                  "paid_at",
                  paidAt));
          db.put(
              "payment",
              "platform",
              payment,
              d(
                  "payment_no",
                  payment,
                  "channel",
                  channel,
                  "channel_txn_no",
                  transaction,
                  "trade_no",
                  no,
                  "status",
                  "paid",
                  "amount_cents",
                  t.n("pay_cents"),
                  "paid_at",
                  paidAt));
          return payStatus(owner, no).with("redirect_url", "/pay/result?trade=" + no);
        });
  }

  @GetMapping("/trades/{no}/payment-status")
  Doc payStatus(@RequestAttribute String owner, @PathVariable String no) {
    var t = db.one("trade", owner, no);
    return t.with(
        "status",
        switch (t.s("status")) {
          case "paid" -> "succeeded";
          case "closed" -> "closed";
          default -> "created";
        },
        "first_order_no",
        t.rows("orders").getFirst().s("order_no"));
  }

  @GetMapping("/me/overview")
  Doc overview(@RequestAttribute String owner) {
    var counts = d("pending_payment", 0, "paid", 0, "shipped", 0, "to_review", 0, "aftersale", 0);
    for (var o : db.list("order", owner)) counts.merge(o.s("status"), 1, (a, b) -> (int) a + 1);
    return d(
        "profile",
        db.one("profile", owner, owner),
        "order_counts",
        counts,
        "coupon_count",
        marketing.coupons(owner, "unused").rows("items").size(),
        "favorite_count",
        db.list("favorite", owner).size(),
        "history_count",
        db.list("history", owner).size(),
        "unread_messages",
        db.list("message", owner).stream().filter(m -> !Boolean.TRUE.equals(m.get("read"))).count(),
        "pending_proposals",
        db.list("proposal", owner).stream().filter(p -> p.s("status").equals("pending")).count());
  }
}
