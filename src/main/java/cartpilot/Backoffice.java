package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.scheduling.annotation.*;
import org.springframework.web.bind.annotation.*;

@RestController
@EnableScheduling
class Backoffice {
  final Store db;
  final Catalog cat;
  final Trade trade;

  Backoffice(Store db, Catalog cat, Trade trade) {
    this.db = db;
    this.cat = cat;
    this.trade = trade;
  }

  static Doc page(List<Doc> list, int page, int size) {
    int p = Math.max(1, page), s = Math.clamp(size, 1, 100);
    return d(
        "items",
        list.stream().skip((long) (p - 1) * s).limit(s).toList(),
        "total",
        list.size(),
        "page",
        p,
        "page_size",
        s);
  }

  List<Doc> all(String kind) {
    return db.sql.query(
        "select payload from records where kind=?", (r, i) -> parse(r.getString(1)), kind);
  }

  List<Doc> shopOrders(String shop) {
    return db.sql.query(
        "select o.payload, r.payload, o.owner from records r join records o on "
            + "o.kind='order' and o.id=r.id where r.kind='order-owner' and r.owner=? order by r.id",
        rs -> {
          var orders = new ArrayList<Doc>();
          while (rs.next()) {
            var reference = parse(rs.getString(2));
            if (rs.getString(3).equals(reference.s("owner"))) orders.add(parse(rs.getString(1)));
          }
          return orders;
        },
        shop);
  }

  static boolean today(String date) {
    return !date.isBlank()
        && Instant.parse(date)
            .atZone(ZoneId.of("Asia/Shanghai"))
            .toLocalDate()
            .equals(LocalDate.now(ZoneId.of("Asia/Shanghai")));
  }

  @GetMapping("/api/merchant/v1/me")
  Doc me(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @RequestAttribute(required = false) String staffRole,
      @RequestAttribute(required = false) String staffName) {
    String role = staffRole == null ? "owner" : staffRole;
    var shop = cat.shop(owner).with("role", role);
    return d(
        "staff",
        d("id", actor, "name", staffName == null ? "店主" : staffName, "role", role),
        "shop",
        shop,
        "shops",
        List.of(shop),
        "permissions",
        MerchantTeam.permissions(role));
  }

  @GetMapping("/api/merchant/v1/dashboard/today")
  Doc merchantDash(@RequestAttribute String owner) {
    var paid = shopOrders(owner).stream().filter(o -> today(o.s("paid_at"))).toList();
    return d(
        "today",
        d(
            "pay_cents",
            paid.stream().mapToLong(o -> o.n("pay_cents")).sum(),
            "orders",
            paid.size(),
            "visitors",
            null,
            "conversion",
            null,
            "compare",
            d("orders", null, "pay_cents", null, "visitors", null, "conversion", null)),
        "trend",
        List.of(),
        "notices",
        List.of(),
        "updated_at",
        now());
  }

  @GetMapping("/api/merchant/v1/dashboard/todos")
  Doc todos(@RequestAttribute String owner) {
    return d(
        "todos",
        List.of(
            d(
                "key",
                "to_ship",
                "label",
                "待发货",
                "count",
                shopOrders(owner).stream().filter(o -> o.s("status").equals("paid")).count(),
                "link",
                "/orders",
                "urgent",
                false)));
  }

  private List<Doc> minuteSeries(List<Doc> orders) {
    Instant first =
        Instant.now().truncatedTo(java.time.temporal.ChronoUnit.MINUTES).minusSeconds(59 * 60);
    var buckets = new ArrayList<Doc>(60);
    for (int i = 0; i < 60; i++)
      buckets.add(d("minute", first.plusSeconds(i * 60L).toString(), "gmv_cents", 0L, "orders", 0));
    for (var order : orders) {
      for (var field : List.of("created_at", "paid_at")) {
        if (!order.containsKey(field)) continue;
        long seconds = Instant.parse(order.s(field)).getEpochSecond() - first.getEpochSecond();
        if (seconds < 0 || seconds >= 3600) continue;
        var bucket = buckets.get((int) (seconds / 60));
        if (field.equals("created_at")) bucket.put("orders", bucket.n("orders") + 1);
        else
          bucket.put(
              "gmv_cents", ((Number) bucket.get("gmv_cents")).longValue() + order.n("pay_cents"));
      }
    }
    return buckets;
  }

  @GetMapping("/api/admin/v1/dashboard/realtime")
  Doc dashboard() {
    var os = all("order");
    return d(
        "gmv_today_cents",
        os.stream().filter(o -> today(o.s("paid_at"))).mapToLong(o -> o.n("pay_cents")).sum(),
        "orders_today",
        os.stream().filter(o -> today(o.s("created_at"))).count(),
        "pay_success_rate",
        null,
        "aftersale_rate",
        null,
        "minute_series",
        minuteSeries(os),
        "health",
        List.of(),
        "mq",
        null,
        "alerts",
        List.of(),
        "degraded",
        List.of("telemetry"));
  }

  Doc ownSku(String shop, String sku) {
    var s = cat.sku(sku);
    if (!shop.equals(cat.catalogEntry(s.s("product_id")).s("shop_id"))) throw Fault.missing();
    return s;
  }

  record Units(long reserved, long sold) {
    static final Units EMPTY = new Units(0, 0);

    Units plus(Units other) {
      return new Units(reserved + other.reserved, sold + other.sold);
    }
  }

  Map<String, Units> unitsBySku(String shop) {
    var units = new HashMap<String, Units>();
    for (var order : shopOrders(shop)) {
      boolean paid = order.containsKey("paid_at");
      if (!paid && !order.s("status").equals("pending_payment")) continue;
      for (var line : order.rows("lines")) {
        long qty = line.n("quantity");
        units.merge(line.s("sku_id"), paid ? new Units(0, qty) : new Units(qty, 0), Units::plus);
      }
    }
    return units;
  }

  Doc inventoryRow(Doc p, Doc sku, int available, Units units, int threshold) {
    return d(
        "sku_id",
        sku.s("id"),
        "product_id",
        p.s("id"),
        "title",
        p.s("title"),
        "image",
        p.s("image"),
        "spec_label",
        sku.obj("spec").values().toString(),
        "available",
        available,
        "reserved",
        units.reserved(),
        "sold",
        units.sold(),
        "alert_threshold",
        threshold);
  }

  Doc inventoryRow(String shop, Doc sku) {
    String id = sku.s("id");
    int threshold = db.find("stock-alert", shop, id).map(row -> row.n("alert_threshold")).orElse(5);
    return inventoryRow(
        cat.catalogEntry(sku.s("product_id")),
        sku,
        sku.n("stock"),
        unitsBySku(shop).getOrDefault(id, Units.EMPTY),
        threshold);
  }

  @GetMapping("/api/merchant/v1/inventory")
  Doc inventory(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size,
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "false", name = "low_only") boolean low) {
    var items = new ArrayList<Doc>();
    var inventory = cat.inventorySnapshot();
    var units = unitsBySku(owner);
    var thresholds = new HashMap<String, Integer>();
    for (var row : db.list("stock-alert", owner))
      thresholds.put(row.s("sku_id"), row.n("alert_threshold"));
    int lowCount = 0;
    for (var p : cat.assortment(false)) {
      if (!p.s("shop_id").equals(owner)
          || Set.of("draft", "rejected", "auditing").contains(ProductManagement.status(p)))
        continue;
      for (var sku : p.rows("skus")) {
        String id = sku.s("id");
        if (!(p.s("title").contains(q) || id.contains(q))) continue;
        int available = inventory.get(id).n("stock"), threshold = thresholds.getOrDefault(id, 5);
        boolean isLow = available <= threshold;
        if (isLow) lowCount++;
        if (!low || isLow)
          items.add(
              inventoryRow(p, sku, available, units.getOrDefault(id, Units.EMPTY), threshold));
      }
    }
    return page(items, page, size).with("low_count", lowCount);
  }

  @PutMapping("/api/merchant/v1/inventory/{id}/alert-threshold")
  Doc threshold(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "threshold/" + id,
        key,
        body,
        () -> {
          var sku = ownSku(owner, id);
          int threshold = Shipping.bounded(body, "alert_threshold", 0, 99999);
          db.put("stock-alert", owner, id, d("sku_id", id, "alert_threshold", threshold));
          return inventoryRow(owner, sku);
        });
  }

  Doc adjust(String shop, String sku, int delta, String reason) {
    var s = ownSku(shop, sku);
    if (delta == 0 || Math.abs((long) delta) > 999999) throw Fault.bad("delta");
    if ((long) s.n("stock") + delta < 0 || (long) s.n("stock") + delta > Integer.MAX_VALUE)
      throw Fault.conflict("无效库存");
    db.sql.update("update inventory set stock=stock+? where sku=?", delta, sku);
    String entry = id();
    db.put(
        "stock-ledger",
        sku,
        entry,
        d(
            "id",
            entry,
            "time",
            now(),
            "biz_type",
            "adjust",
            "biz_no",
            entry,
            "delta_available",
            delta,
            "delta_reserved",
            0,
            "operator",
            shop,
            "reason",
            reason));
    return d("ledger_id", entry, "item", inventoryRow(shop, cat.sku(sku)));
  }

  @PostMapping("/api/merchant/v1/inventory/adjustments")
  Doc adjust(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "stock-adjust",
        key,
        b,
        () -> adjust(owner, b.need("sku_id"), b.n("delta"), b.need("reason")));
  }

  @GetMapping("/api/merchant/v1/inventory/{sku}/ledger")
  Doc ledger(@RequestAttribute String owner, @PathVariable String sku) {
    ownSku(owner, sku);
    return items(db.list("stock-ledger", sku));
  }

  Doc merchantOrder(Doc o) {
    var a = o.obj("address");
    var out =
        o.with(
            "buyer_masked",
            "买家",
            "item_summary",
            o.rows("lines").getFirst().s("title"),
            "image",
            o.rows("lines").getFirst().s("image"),
            "quantity",
            o.rows("lines").stream().mapToInt(l -> l.n("quantity")).sum(),
            "receiver",
            d("name", "买家", "phone_masked", a.s("phone_masked"), "address_masked", a.s("region")),
            "price",
            o.obj("price")
                .with(
                    "commission_cents",
                    SettlementCycles.amount(o, "commission_cents"),
                    "platform_subsidy_cents",
                    SettlementCycles.amount(o, "subsidy_cents"),
                    "settle_cents",
                    o.n("pay_cents")
                        + SettlementCycles.amount(o, "subsidy_cents")
                        - SettlementCycles.amount(o, "commission_cents")
                        - SettlementCycles.amount(o, "refunded_cents")));
    out.remove("address");
    return out;
  }

  @GetMapping("/api/merchant/v1/orders")
  Doc orders(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size,
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "") String from,
      @RequestParam(defaultValue = "") String to,
      @RequestParam(defaultValue = "false") boolean overdue) {
    Instant start, end;
    try {
      start = from.isBlank() ? Instant.MIN : Instant.parse(from);
      end = to.isBlank() ? Instant.MAX : Instant.parse(to);
    } catch (java.time.format.DateTimeParseException invalid) {
      throw Fault.bad("from/to");
    }
    if (start.isAfter(end)) throw Fault.bad("from/to");
    String term = q.strip().toLowerCase(Locale.ROOT);
    var counts = new HashMap<String, Integer>();
    for (String value : List.of("paid", "shipped", "completed", "pending_payment", "closed"))
      counts.put(value, 0);
    var result = new ArrayList<Doc>();
    Instant updated = Instant.now();
    int atRisk = 0, pastDue = 0;
    for (var order : shopOrders(owner)) {
      Instant created = Instant.parse(order.s("created_at"));
      if (created.isBefore(start) || created.isAfter(end)) continue;
      if (!term.isEmpty()
          && !order.s("order_no").toLowerCase(Locale.ROOT).contains(term)
          && !(term.matches("[0-9]{4}") && order.obj("address").s("phone_masked").endsWith(term))
          && order.rows("lines").stream()
              .noneMatch(line -> line.s("title").toLowerCase(Locale.ROOT).contains(term))) continue;
      String state = order.s("status");
      counts.merge(state, 1, Integer::sum);
      boolean risk = false;
      if (state.equals("paid") && !order.s("paid_at").isBlank()) {
        Instant due =
            order.s("ship_deadline").isBlank()
                ? Instant.parse(order.s("paid_at")).plus(Duration.ofHours(48))
                : Instant.parse(order.s("ship_deadline"));
        risk = !due.isAfter(updated.plus(Duration.ofHours(6)));
        if (risk) atRisk++;
        if (!due.isAfter(updated)) pastDue++;
        order = order.with("ship_deadline", due.toString());
      }
      if ((status.isBlank() || status.equals("all") || status.equals(state)) && (!overdue || risk))
        result.add(merchantOrder(order).with("overdue_risk", risk));
    }
    result.sort(
        Comparator.comparing((Doc row) -> Instant.parse(row.s("created_at")))
            .reversed()
            .thenComparing(row -> row.s("order_no")));
    return page(result, page, size)
        .with(
            "counts",
            counts,
            "view_updated_at",
            updated.toString(),
            "overdue_count",
            atRisk,
            "past_due_count",
            pastDue);
  }

  @GetMapping("/api/merchant/v1/orders/{no}")
  Doc order(@RequestAttribute String owner, @PathVariable String no) {
    return detail(owner, trade.one(db.one("order-owner", owner, no).s("owner"), no));
  }

  private Doc detail(String shop, Doc order) {
    return merchantOrder(order)
        .with(
            "notes",
            notes(shop, order.s("order_no")),
            "carriers",
            List.of("顺丰速运", "中通快递", "京东物流", "圆通速递", "韵达快递", "EMS"));
  }

  private List<Doc> notes(String shop, String no) {
    return db.find("merchant-order-notes", shop, no)
        .map(row -> row.rows("notes"))
        .orElseGet(ArrayList::new);
  }

  @PostMapping("/api/merchant/v1/orders/{no}/notes")
  Doc addNote(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @PathVariable String no,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        actor,
        "order-note/" + owner + "/" + no,
        key,
        body,
        () -> {
          db.one("order-owner", owner, no);
          var entries = notes(owner, no);
          if (entries.size() >= 100) throw Fault.conflict("此单已达 100 条备注上限");
          String author =
              actor.equals(owner) ? "店主" : db.one("team-member", owner, actor).s("name");
          entries.add(d("text", Shipping.text(body, "text", 200), "by", author, "time", now()));
          return db.put("merchant-order-notes", owner, no, d("notes", entries));
        });
  }

  @PostMapping("/api/merchant/v1/orders/{no}/receiver-reveal")
  Doc reveal(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    String day = LocalDate.now(ZoneId.of("Asia/Shanghai")).toString();
    return db.write(
        () -> {
          String buyer = db.one("order-owner", owner, no).s("owner");
          var order = trade.one(buyer, no);
          var receipt =
              db.once(
                  "reveal/" + actor + "/" + day,
                  owner + "/" + no,
                  key,
                  d(),
                  () -> {
                    int used = db.find("reveal-count", actor, day).map(r -> r.n("used")).orElse(0);
                    if (used >= 50) throw new Fault(429, "RATE_LIMITED", "当日查看次数已用完");
                    db.put("reveal-count", actor, day, d("used", used + 1));
                    db.put(
                        "reveal-audit",
                        actor,
                        id(),
                        d("order_no", no, "shop_id", owner, "at", now()));
                    return d("remaining_today", 49 - used);
                  });
          var address = order.obj("address");
          var phone =
              db.find("order-phone", buyer, no)
                  .map(r -> r.s("phone"))
                  .orElse(address.s("phone_masked"));
          return receipt.with(
              "name",
              address.s("receiver"),
              "phone",
              phone,
              "address",
              address.s("region") + " " + address.s("detail"));
        });
  }

  Doc notify(String owner, String type, String title, String body, String link) {
    var n = id();
    return db.put(
        "message",
        owner,
        n,
        d(
            "id",
            n,
            "type",
            type,
            "title",
            title,
            "body",
            body,
            "link",
            link,
            "created_at",
            now(),
            "read",
            false));
  }

  Doc transition(String owner, Doc o, String status, List<String> actions) {
    var timeline = o.rows("timeline");
    timeline.add(d("status", status, "time", now()));
    var result =
        o.with("status", status, status + "_at", now(), "actions", actions, "timeline", timeline);
    return db.put("order", owner, o.s("order_no"), result);
  }

  @PostMapping("/api/merchant/v1/orders/{no}/shipment")
  Doc ship(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(owner, "ship/" + no, key, b, () -> applyShipment(owner, no, b));
  }

  private Doc applyShipment(String owner, String no, Doc b) {
    var who = db.one("order-owner", owner, no).s("owner");
    var o = trade.one(who, no);
    if (!o.s("status").equals("paid") || !o.s("aftersale").equals("none"))
      throw Fault.conflict("订单不可发货");
    var shipment =
        d(
            "carrier",
            Shipping.text(b, "carrier", 40),
            "waybill_no",
            Shipping.text(b, "waybill_no", 80),
            "events",
            List.of(d("time", now(), "status", "已发货", "description", "商家已发货")));
    notify(who, "trade", "订单已发货", b.s("carrier"), "/orders/" + no);
    var deadline = Instant.now().plus(Duration.ofDays(10));
    CommerceDeadlines.add(db, "receipt", who, no, deadline);
    return detail(
        owner,
        transition(
            who,
            o.with("shipment", shipment, "auto_confirm_at", deadline.toString()),
            "shipped",
            List.of("track", "confirm")));
  }

  @PostMapping("/api/merchant/v1/orders/shipments/batch")
  Doc batchShip(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    var items = body.rows("items");
    if (items.isEmpty() || items.size() > 100) throw Fault.bad("items");
    return db.once(
        owner,
        "shipment-batch",
        key,
        body,
        () -> {
          var results = new ArrayList<Doc>();
          for (var item : items) {
            String no = item.s("order_no");
            try {
              applyShipment(owner, no, item);
              results.add(d("id", no, "ok", true));
            } catch (Fault e) {
              results.add(d("id", no, "ok", false, "code", e.code, "message", e.getMessage()));
            }
          }
          return d("results", results);
        });
  }

  @GetMapping("/api/buyer/v1/orders/{no}/tracking")
  Doc tracking(@RequestAttribute String owner, @PathVariable String no) {
    var o = trade.one(owner, no);
    if (!o.containsKey("shipment")) throw Fault.missing();
    return o.obj("shipment");
  }

  @PostMapping("/api/buyer/v1/orders/{no}/confirm-receipt")
  Doc confirm(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "confirm/" + no,
        key,
        d(),
        () -> {
          var o = trade.one(owner, no);
          return finishReceipt(owner, o);
        });
  }

  Doc finishReceipt(String owner, Doc order) {
    if (!order.s("status").equals("shipped") || order.s("aftersale").equals("in_progress"))
      throw Fault.conflict("订单当前不可收货");
    CommerceDeadlines.remove(db, "receipt", owner, order.s("order_no"));
    LogisticsEvents.completeFollow(db, owner, order.s("order_no"));
    return transition(
        owner, order, "completed", List.of("track", "aftersale", "review", "rebuy", "delete"));
  }

  void close(String who, Doc t) {
    if (!t.s("status").equals("pending_payment")) throw Fault.conflict("订单不可关闭");
    for (var brief : t.rows("orders")) {
      var o = trade.one(who, brief.s("order_no"));
      for (var l : o.rows("lines"))
        if (l.containsKey("flash_item")) FlashSales.releaseOrder(db, who, l);
        else {
          db.sql.update(
              "update inventory set stock=stock+? where sku=?", l.n("quantity"), l.s("sku_id"));
          StockLedger.append(
              db, l.s("sku_id"), t.s("trade_no"), "release", l.n("quantity"), -l.n("quantity"), 0);
        }
      LogisticsEvents.completeFollow(db, who, o.s("order_no"));
      transition(who, o, "closed", List.of("rebuy", "delete"));
    }
    for (var c : db.list("coupon", who))
      if (c.s("trade_no").equals(t.s("trade_no")))
        db.put("coupon", who, c.s("id"), c.with("status", "unused", "trade_no", ""));
    CommerceDeadlines.remove(db, "pay", who, t.s("trade_no"));
    db.put("trade", who, t.s("trade_no"), t.with("status", "closed"));
  }

  @PostMapping("/api/buyer/v1/orders/{no}/cancel")
  Doc cancel(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "cancel/" + no,
        key,
        d(),
        () -> {
          var o = trade.one(owner, no);
          close(owner, db.one("trade", owner, o.s("trade_no")));
          return trade.one(owner, no);
        });
  }

  private List<Doc> inbox(String owner, String actor) {
    var rows = db.list("message", owner);
    if (owner.equals(actor)) return rows;
    var receipts = new HashSet<String>();
    for (var row : db.list("inbox-read", actor)) receipts.add(row.s("id"));
    return rows.stream().map(row -> row.with("read", receipts.contains(row.s("id")))).toList();
  }

  @GetMapping("/api/{side:buyer|merchant}/v1/messages")
  Doc messages(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @RequestParam(defaultValue = "all") String type) {
    var rows = inbox(owner, actor);
    return items(rows.stream().filter(m -> type.equals("all") || type.equals(m.s("type"))).toList())
        .with("unread", rows.stream().filter(m -> !Boolean.TRUE.equals(m.get("read"))).count());
  }

  @PostMapping("/api/{side:buyer|merchant}/v1/messages/read")
  Doc read(@RequestAttribute String owner, @RequestAttribute String actor, @RequestBody Doc body) {
    return db.write(
        () -> {
          for (var m : inbox(owner, actor))
            if ((Boolean.TRUE.equals(body.get("all"))
                    && (body.s("type").isBlank()
                        || body.s("type").equals("all")
                        || body.s("type").equals(m.s("type"))))
                || ((List<?>) body.getOrDefault("ids", List.of())).contains(m.s("id"))) {
              if (owner.equals(actor)) db.put("message", owner, m.s("id"), m.with("read", true));
              else db.put("inbox-read", actor, m.s("id"), d("id", m.s("id"), "shop_id", owner));
            }
          return d("unread", messages(owner, actor, "all").get("unread"));
        });
  }

  @GetMapping("/api/admin/v1/merchants/{shop}/staff/{account}/messages/unread")
  Doc unread(@PathVariable String shop, @PathVariable String account) {
    cat.shop(shop);
    String owner =
        db.find("shop-owner", "platform", shop).map(row -> row.s("applicant")).orElse(shop);
    boolean isOwner =
        account.equals(owner)
            || account.equals(shop)
            || (shop.equals("s-voyage") && account.equals("merchant"));
    if (!isOwner) db.one("team-member", shop, account);
    return d(
        "account_id",
        account,
        "scope",
        "merchant_account",
        "unread",
        messages(shop, isOwner ? shop : account, "all").get("unread"));
  }

  @GetMapping("/api/merchant/v1/finance/account")
  Doc account(@RequestAttribute String owner, @RequestAttribute String actor) {
    return finance(owner).with("staff_id", actor);
  }

  Doc finance(String owner) {
    var orders = shopOrders(owner);
    Set<String> settled = new HashSet<>();
    for (var marker : db.list("cycle-order", owner))
      if (marker.s("status").equals("settled")) settled.add(marker.s("order_no"));
    long pending = 0, available = 0;
    for (var o : orders) {
      long amount =
          o.n("pay_cents")
              + SettlementCycles.amount(o, "subsidy_cents")
              - SettlementCycles.amount(o, "refunded_cents")
              - SettlementCycles.amount(o, "commission_cents");
      if (o.s("status").equals("completed")
          && (!o.s("settlement_policy").equals("cycle") || settled.contains(o.s("order_no"))))
        available += amount;
      else if (o.containsKey("paid_at")) pending += amount;
    }
    long frozen = 0;
    for (var withdrawal : db.list("withdrawal", owner)) {
      String state = withdrawal.s("status");
      if (state.equals("paid")) available -= withdrawal.n("amount_cents");
      else if (state.equals("pending_review")) {
        frozen += withdrawal.n("amount_cents");
        available -= withdrawal.n("amount_cents");
      }
    }
    return d(
        "shop_id",
        owner,
        "staff_id",
        "merchant",
        "pending_cents",
        pending,
        "available_cents",
        available,
        "frozen_cents",
        frozen,
        "min_withdraw_cents",
        10000,
        "bank_masked",
        "未绑定");
  }
}
