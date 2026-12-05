package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;

@RestController
class FlashSales {
  final Store db;
  final Trade trade;
  final Backoffice office;
  final Catalog cat;

  FlashSales(Store db, Trade trade, Backoffice office, Catalog cat) {
    this.db = db;
    this.trade = trade;
    this.office = office;
    this.cat = cat;
  }

  static Instant at(Doc row, String field) {
    return Marketing.time(row.need(field));
  }

  static String phase(Doc s) {
    var now = Instant.now();
    if (now.isBefore(at(s, "starts_at"))) return "upcoming";
    return now.isBefore(at(s, "ends_at")) ? "live" : "ended";
  }

  @PostMapping("/api/admin/v1/flash-sales/sessions")
  Doc create(@RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "flash-create",
        key,
        b,
        () -> {
          var deadline = at(b, "register_deadline");
          if (!deadline.isAfter(Instant.now())
              || !deadline.isBefore(at(b, "starts_at"))
              || !at(b, "starts_at").isBefore(at(b, "ends_at"))) throw Fault.bad("场次时间");
          String id = id();
          if (db.find("campaign-op", "flash_session", key).isPresent())
            throw Fault.conflict("创建请求号已使用");
          db.put("campaign-op", "flash_session", key, d("id", id));
          return db.put(
              "flash-session",
              "platform",
              id,
              d(
                  "id",
                  id,
                  "title",
                  b.need("title"),
                  "starts_at",
                  b.s("starts_at"),
                  "ends_at",
                  b.s("ends_at"),
                  "register_deadline",
                  b.s("register_deadline"),
                  "warmup",
                  "not_started"));
        });
  }

  List<Doc> registrations(String sid) {
    return db.list("flash-item", "platform").stream()
        .filter(i -> i.s("session_id").equals(sid))
        .toList();
  }

  @GetMapping("/api/merchant/v1/flash-sales/sessions")
  Doc sessions(@RequestAttribute String owner) {
    return items(
            db.list("flash-session", "platform").stream()
                .map(
                    s ->
                        s.with(
                            "open",
                            at(s, "register_deadline").isAfter(Instant.now()),
                            "registered",
                            registrations(s.s("id")).stream()
                                .filter(i -> i.s("shop_id").equals(owner))
                                .count()))
                .toList())
        .with("server_time", now());
  }

  @GetMapping("/api/merchant/v1/flash-sales/skus")
  Doc skus(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        cat.assortment(true).stream()
            .flatMap(p -> p.rows("skus").stream().map(s -> s.with("product_id", p.s("id"))))
            .filter(
                s -> {
                  var p = cat.product(s.s("product_id"));
                  return owner.equals(p.s("shop_id"))
                      && (q.isBlank() || p.s("title").contains(q) || s.s("id").equals(q));
                })
            .map(
                s -> {
                  var actual = cat.sku(s.s("id"));
                  return d(
                      "sku_id",
                      s.s("id"),
                      "title",
                      cat.product(s.s("product_id")).s("title"),
                      "spec_label",
                      s.obj("spec").values().toString(),
                      "available",
                      actual.n("stock"),
                      "price_cents",
                      actual.n("price_cents"));
                })
            .toList(),
        page,
        size);
  }

  @GetMapping("/api/merchant/v1/flash-sales/registrations")
  Doc mine(@RequestAttribute String owner) {
    return items(
        db.list("flash-item", "platform").stream()
            .filter(i -> owner.equals(i.s("shop_id")))
            .toList());
  }

  @PostMapping("/api/merchant/v1/flash-sales/sessions/{id}/registrations")
  Doc register(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "flash-register/" + id,
        key,
        b,
        () -> {
          var s = db.one("flash-session", "platform", id);
          if (!at(s, "register_deadline").isAfter(Instant.now())) throw Fault.conflict("报名已结束");
          var sku = office.ownSku(owner, b.need("sku_id"));
          int price = b.n("flash_price_cents"),
              qty = b.n("quantity"),
              limit = b.n("per_user_limit");
          if (price < 1
              || price >= sku.n("price_cents")
              || qty < 1
              || qty > Math.min(10000, sku.n("stock"))
              || limit < 1
              || limit > 5) throw Fault.bad("活动价格、库存或限购数量");
          if (registrations(id).stream()
              .anyMatch(
                  i -> i.s("sku_id").equals(sku.s("id")) && !i.s("status").equals("rejected")))
            throw Fault.conflict("规格已报名");
          String rid = id();
          var p = cat.product(sku.s("product_id"));
          return db.put(
              "flash-item",
              "platform",
              rid,
              d(
                  "id",
                  rid,
                  "activity_sku_id",
                  rid,
                  "sku_id",
                  sku.s("id"),
                  "shop_id",
                  owner,
                  "shop_name",
                  cat.shop(owner).s("name"),
                  "product_id",
                  p.s("id"),
                  "title",
                  p.s("title"),
                  "image",
                  p.s("image"),
                  "spec_label",
                  sku.obj("spec").values().toString(),
                  "session_id",
                  id,
                  "session_title",
                  s.s("title"),
                  "flash_price_cents",
                  price,
                  "price_cents",
                  sku.n("price_cents"),
                  "quantity",
                  qty,
                  "total",
                  qty,
                  "remaining",
                  qty,
                  "per_user_limit",
                  limit,
                  "created_at",
                  now(),
                  "status",
                  "pending"));
        });
  }

  @PostMapping("/api/admin/v1/flash-sales/registrations/{id}/decision")
  Doc decide(
      @PathVariable String id, @RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "flash-decide/" + id,
        key,
        b,
        () -> {
          var i = db.one("flash-item", "platform", id);
          var s = db.one("flash-session", "platform", i.s("session_id"));
          if (!phase(s).equals("upcoming") || !i.s("status").equals("pending"))
            throw Fault.conflict("报名不可审核");
          Doc next =
              switch (b.need("decision")) {
                case "approve" -> {
                  if (db.sql.update(
                          "update inventory set stock=stock-? where sku=? and stock>=?",
                          i.n("total"),
                          i.s("sku_id"),
                          i.n("total"))
                      != 1) throw Fault.conflict("可分配库存不足");
                  StockLedger.append(
                      db, i.s("sku_id"), id, "flash_allocate", -i.n("total"), i.n("total"), 0);
                  yield i.with("status", "approved");
                }
                case "reject" -> i.with("status", "rejected", "reject_reason", b.need("reason"));
                default -> throw Fault.bad("decision");
              };
          return db.put("flash-item", "platform", id, next);
        });
  }

  @GetMapping("/api/admin/v1/flash-sales/sessions/{id}")
  Doc detail(@PathVariable String id) {
    var s = db.one("flash-session", "platform", id);
    var all = registrations(id);
    return s.with(
        "registrations",
        all,
        "items",
        all.stream().filter(i -> i.s("status").equals("approved")).toList());
  }

  @PostMapping("/api/admin/v1/flash-sales/sessions/{id}/warmup")
  Doc warm(@PathVariable String id) {
    return db.write(
        () -> {
          var s = detail(id);
          if (phase(s).equals("ended") || s.rows("items").isEmpty()) throw Fault.conflict("场次不可预热");
          db.put(
              "flash-session",
              "platform",
              id,
              db.one("flash-session", "platform", id)
                  .with("warmup", "ready", "warmup_checked_at", now()));
          return warmStatus(id);
        });
  }

  @GetMapping("/api/admin/v1/flash-sales/sessions/{id}/warmup-status")
  Doc warmStatus(@PathVariable String id) {
    var s = detail(id);
    return d(
        "warmup",
        s.s("warmup"),
        "checked_at",
        s.s("warmup_checked_at"),
        "items",
        s.rows("items").stream()
            .map(i -> i.with("db_remaining", i.n("remaining"), "cache_remaining", null))
            .toList());
  }

  @GetMapping("/api/buyer/v1/flash-sales")
  Doc browse() {
    return d(
        "server_time",
        now(),
        "sessions",
        db.list("flash-session", "platform").stream()
            .map(
                s ->
                    s.with(
                        "status",
                        phase(s),
                        "server_time",
                        now(),
                        "items",
                        registrations(s.s("id")).stream()
                            .filter(i -> i.s("status").equals("approved"))
                            .map(
                                i ->
                                    i.with(
                                        "sold_out",
                                        i.n("remaining") == 0,
                                        "sold_ratio",
                                        1.0 - (double) i.n("remaining") / i.n("total")))
                            .toList()))
            .toList());
  }

  Doc live(String item) {
    var i = db.one("flash-item", "platform", item);
    var s = db.one("flash-session", "platform", i.s("session_id"));
    if (!i.s("status").equals("approved") || !phase(s).equals("live"))
      throw new Fault(409, "FLASH_ENDED", "场次未开放");
    if (i.n("remaining") < 1) throw new Fault(409, "SOLD_OUT", "活动已售罄");
    return i;
  }

  @PostMapping("/api/buyer/v1/flash-sales/{id}/tokens")
  Doc admit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody(required = false) Doc input,
      @RequestHeader("Idempotency-Key") String key) {
    Doc b = input == null ? d() : input;
    return db.once(
        owner,
        "flash-admit/" + id,
        key,
        b,
        () -> {
          live(id);
          var addr =
              b.s("address_id").isBlank()
                  ? db.list("address", owner).stream()
                      .filter(a -> Boolean.TRUE.equals(a.get("is_default")))
                      .findFirst()
                      .orElseThrow(() -> Fault.bad("默认收货地址"))
                  : db.one("address", owner, b.s("address_id"));
          String t = id();
          db.put(
              "flash-token",
              owner,
              t,
              d(
                  "activity",
                  id,
                  "address_id",
                  addr.s("id"),
                  "expires_at",
                  Instant.now().plusSeconds(60).toString()));
          return d("token", t);
        });
  }

  @PostMapping("/api/buyer/v1/flash-sales/{id}/orders")
  Doc submit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "flash-order/" + id,
        key,
        b,
        () -> {
          String token = b.need("token");
          var ticket = db.one("flash-token", owner, token);
          if (!id.equals(ticket.s("activity"))) throw Fault.missing();
          if (ticket.containsKey("reservation_id"))
            return reservation(owner, ticket.s("reservation_id"));
          if (!at(ticket, "expires_at").isAfter(Instant.now())) throw Fault.conflict("令牌过期");
          var item = live(id);
          int bought = db.find("flash-limit", owner, id).map(r -> r.n("count")).orElse(0);
          if (bought >= item.n("per_user_limit"))
            throw new Fault(409, "FLASH_LIMIT_REACHED", "已达到限购数量");
          var addr = db.one("address", owner, ticket.s("address_id"));
          var line =
              trade
                  .line(item.s("sku_id"), 1, true)
                  .with("flash_item", id, "price_cents", item.n("flash_price_cents"));
          var lines = List.of(line);
          String cid = id();
          var groups = trade.groups(lines).stream().map(g -> g.with("reduction", 0)).toList();
          db.find("address-phone", owner, addr.s("id"))
              .ifPresent(phone -> db.put("checkout-phone", owner, cid, phone));
          db.put(
              "checkout",
              owner,
              cid,
              trade.marketing.price(
                  owner,
                  d(
                      "id",
                      cid,
                      "version",
                      "1",
                      "source",
                      "flash",
                      "expires_at",
                      Instant.now().plusSeconds(60).toString(),
                      "address",
                      addr,
                      "shops",
                      groups,
                      "price",
                      trade.price(lines)),
                  d()));
          db.put("flash-item", "platform", id, item.with("remaining", item.n("remaining") - 1));
          db.put("flash-limit", owner, id, d("count", bought + 1));
          var order = trade.order(owner, id(), d("checkout_session_id", cid, "version", "1"));
          String rid = id();
          db.put("flash-token", owner, token, ticket.with("reservation_id", rid));
          return db.put(
              "flash-reservation",
              owner,
              rid,
              d("reservation_id", rid, "status", "created", "trade_no", order.s("trade_no")));
        });
  }

  @PostMapping("/api/admin/v1/flash-sales/activities/{id}/reconcile")
  Doc reconcile(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "flash-reconcile/" + id,
        key,
        d(),
        () -> {
          var item = db.one("flash-item", "platform", id);
          if (!item.s("status").equals("approved")) throw Fault.conflict("活动未通过审核");
          var session = db.one("flash-session", "platform", item.s("session_id"));
          int occupied = 0, pending = 0;
          for (var order : office.shopOrders(item.s("shop_id")))
            if (!order.s("status").equals("closed"))
              for (var line : order.rows("lines"))
                if (id.equals(line.s("flash_item"))) {
                  occupied += line.n("quantity");
                  if (order.s("status").equals("pending_payment")) pending += line.n("quantity");
                }
          int expected =
              Boolean.TRUE.equals(session.get("released")) ? 0 : item.n("quantity") - occupied;
          if (expected < 0) throw Fault.conflict("已下单数量超过活动分配库存");
          int previous = item.n("remaining");
          if (previous != expected)
            db.put("flash-item", "platform", id, item.with("remaining", expected));
          return d(
              "activity_sku_id",
              id,
              "status",
              item.s("status"),
              "remaining",
              expected,
              "pending",
              pending,
              "previous_remaining",
              previous,
              "corrected",
              previous != expected);
        });
  }

  @GetMapping("/api/buyer/v1/flash-sales/reservations/{rid}")
  Doc reservation(@RequestAttribute String owner, @PathVariable String rid) {
    return db.one("flash-reservation", owner, rid);
  }

  @Scheduled(fixedDelay = 30000)
  void releaseEnded() {
    db.write(
        () -> {
          for (var s : db.list("flash-session", "platform"))
            if (phase(s).equals("ended") && !Boolean.TRUE.equals(s.get("released"))) {
              for (var i : registrations(s.s("id")))
                if (i.s("status").equals("approved")) {
                  db.sql.update(
                      "update inventory set stock=stock+? where sku=?",
                      i.n("remaining"),
                      i.s("sku_id"));
                  if (i.n("remaining") > 0)
                    StockLedger.append(
                        db,
                        i.s("sku_id"),
                        i.s("id"),
                        "flash_end",
                        i.n("remaining"),
                        -i.n("remaining"),
                        0);
                  db.put("flash-item", "platform", i.s("id"), i.with("remaining", 0));
                }
              db.put("flash-session", "platform", s.s("id"), s.with("released", true));
            }
          return true;
        });
  }

  static void releaseOrder(Store db, String owner, Doc line) {
    var i = db.one("flash-item", "platform", line.s("flash_item"));
    var session = db.one("flash-session", "platform", i.s("session_id"));
    if (Boolean.TRUE.equals(session.get("released"))) {
      db.sql.update(
          "update inventory set stock=stock+? where sku=?", line.n("quantity"), line.s("sku_id"));
      StockLedger.append(
          db,
          line.s("sku_id"),
          line.s("id"),
          "flash_release",
          line.n("quantity"),
          -line.n("quantity"),
          0);
    } else
      db.put(
          "flash-item",
          "platform",
          i.s("id"),
          i.with("remaining", i.n("remaining") + line.n("quantity")));
    var limit = db.one("flash-limit", owner, i.s("id"));
    db.put(
        "flash-limit",
        owner,
        i.s("id"),
        limit.with("count", limit.n("count") - line.n("quantity")));
  }
}
