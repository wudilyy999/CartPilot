package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class Returns {
  final Store db;
  final Trade trade;
  final Backoffice ops;

  Returns(Store db, Trade trade, Backoffice ops) {
    this.db = db;
    this.trade = trade;
    this.ops = ops;
  }

  @GetMapping("/api/buyer/v1/aftersale/eligibility")
  Doc eligibility(@RequestAttribute String owner, @RequestParam("order_item_id") String item) {
    for (var o : db.list("order", owner))
      for (var l : o.rows("lines"))
        if (l.s("id").equals(item)) {
          var claims =
              db.list("return", owner).stream()
                  .filter(a -> a.obj("line").s("id").equals(item))
                  .toList();
          int refunded = 0, units = 0;
          String active = "";
          for (var a : claims) {
            if (a.s("status").equals("refunded")) {
              refunded += a.n("amount_cents");
              units += a.n("quantity");
            } else if (!Set.of("closed", "cancelled", "rejected").contains(a.s("status")))
              active = a.s("as_no");
          }
          String status = o.s("status");
          Instant end =
              o.containsKey("completed_at")
                  ? Instant.parse(o.s("completed_at")).plus(Duration.ofDays(15))
                  : Instant.now().plus(Duration.ofDays(15));
          var types =
              active.isEmpty() && end.isAfter(Instant.now()) && units < l.n("quantity")
                  ? switch (status) {
                    case "paid" -> List.of("refund_only");
                    case "shipped", "completed" -> List.of("return_refund");
                    default -> List.of();
                  }
                  : List.of();
          return d(
              "order_no",
              o.s("order_no"),
              "order_status",
              status,
              "order_item_id",
              item,
              "types",
              types,
              "line",
              l,
              "max_quantity",
              l.n("quantity") - units,
              "max_amount_cents",
              l.n("pay_cents") - refunded,
              "deadline",
              end.toString(),
              "reasons",
              List.of("不再需要", "商品问题"),
              "active_as_no",
              active.isBlank() ? null : active);
        }
    throw Fault.missing();
  }

  @PostMapping("/api/buyer/v1/aftersales")
  Doc apply(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "return",
        key,
        b,
        () -> {
          var e = eligibility(owner, b.need("order_item_id"));
          int qty = b.n("quantity"), amount = b.n("amount_cents");
          if (!((List<?>) e.get("types")).contains(b.s("type"))
              || qty <= 0
              || qty > e.n("max_quantity")
              || amount <= 0
              || amount
                  > Math.min((long) qty * e.obj("line").n("price_cents"), e.n("max_amount_cents")))
            throw Fault.bad("退款范围");
          var o = trade.one(owner, e.s("order_no"));
          String no = id();
          var a =
              d(
                  "as_no",
                  no,
                  "order_no",
                  o.s("order_no"),
                  "line",
                  e.obj("line"),
                  "shop",
                  o.obj("shop"),
                  "type",
                  b.s("type"),
                  "reason",
                  b.need("reason"),
                  "quantity",
                  qty,
                  "amount_cents",
                  amount,
                  "created_at",
                  now(),
                  "logs",
                  List.of());
          db.put("return-owner", o.obj("shop").s("id"), no, d("owner", owner, "as_no", no));
          MerchantEvents.append(db, o.obj("shop").s("id"), "new_aftersale", no);
          return step(owner, a, "requested", "buyer");
        });
  }

  Doc step(String who, Doc a, String state, String actor) {
    var logs = a.rows("logs");
    logs.add(d("time", now(), "actor", actor, "action", state));
    var actions =
        switch (state) {
          case "requested" -> List.of("cancel");
          case "returning" -> List.of("ship_return", "cancel");
          case "rejected" -> List.of("escalate");
          default -> List.of();
        };
    var updated =
        db.put(
            "return", who, a.s("as_no"), a.with("status", state, "logs", logs, "actions", actions));
    var o = trade.one(who, a.s("order_no"));
    int refunded = 0;
    var byLine = new HashMap<String, Integer>();
    boolean active = false;
    for (var c : db.list("return", who))
      if (c.s("order_no").equals(o.s("order_no"))) {
        if (c.s("status").equals("refunded")) {
          refunded += c.n("amount_cents");
          byLine.merge(c.obj("line").s("id"), c.n("amount_cents"), Integer::sum);
        }
        if (Set.of("requested", "returning", "returned", "escalated", "approved")
            .contains(c.s("status"))) active = true;
      }
    String badge =
        active
            ? "in_progress"
            : refunded == 0
                ? "none"
                : refunded == o.n("pay_cents") ? "refunded" : "partially_refunded";
    int commission = 0;
    long remainingSubsidy = 0;
    for (var line : o.rows("lines")) {
      int paid = line.n("pay_cents"), returned = byLine.getOrDefault(line.s("id"), 0);
      long originalSubsidy = SettlementCycles.amount(line, "platform_discount_cents");
      long subsidy =
          paid == 0
              ? originalSubsidy
              : originalSubsidy - (originalSubsidy * returned + paid / 2) / paid;
      remainingSubsidy += subsidy;
      long amount = paid - returned + subsidy;
      commission +=
          CategoryAdmin.fee(
              amount, ((Number) line.getOrDefault("commission_rate_bp", 0)).intValue());
    }
    if (state.equals("refunded"))
      updated =
          db.put(
              "return",
              who,
              a.s("as_no"),
              updated.with(
                  "subsidy_return_cents",
                  SettlementCycles.amount(o, "subsidy_cents") - remainingSubsidy,
                  "commission_return_cents",
                  SettlementCycles.amount(o, "commission_cents") - commission));
    db.put(
        "order",
        who,
        o.s("order_no"),
        o.with(
            "aftersale",
            badge,
            "subsidy_cents",
            remainingSubsidy,
            "refunded_cents",
            refunded,
            "commission_cents",
            commission));
    ops.notify(who, "aftersale", "售后状态更新", state, "/aftersale/" + a.s("as_no"));
    return updated;
  }

  @GetMapping("/api/buyer/v1/aftersales")
  Doc list(@RequestAttribute String owner) {
    return items(db.list("return", owner));
  }

  @GetMapping("/api/buyer/v1/aftersales/{no}")
  Doc read(@RequestAttribute String owner, @PathVariable String no) {
    return db.one("return", owner, no);
  }

  @PostMapping("/api/buyer/v1/aftersales/{no}/{action:cancel|return-shipment|escalate}")
  Doc buyer(
      @RequestAttribute String owner,
      @PathVariable String no,
      @PathVariable String action,
      @RequestBody(required = false) Doc input,
      @RequestHeader("Idempotency-Key") String key) {
    var b = input == null ? d() : input;
    return db.once(
        owner,
        "return/" + no + "/" + action,
        key,
        b,
        () -> {
          var a = read(owner, no);
          return switch (action) {
            case "cancel" -> {
              require(a, "requested", "returning");
              yield step(owner, a, "cancelled", "buyer");
            }
            case "return-shipment" -> {
              require(a, "returning");
              yield step(
                  owner,
                  a.with("return_waybill", b.need("waybill_no"), "carrier", b.need("carrier")),
                  "returned",
                  "buyer");
            }
            case "escalate" -> {
              require(a, "rejected");
              var e = eligibility(owner, a.obj("line").s("id"));
              if (!e.s("active_as_no").isBlank()
                  || e.n("max_quantity") < a.n("quantity")
                  || e.n("max_amount_cents") < a.n("amount_cents")) throw Fault.conflict("已有其他售后");
              yield step(owner, a, "escalated", "buyer");
            }
            default -> throw Fault.missing();
          };
        });
  }

  static void require(Doc a, String... states) {
    if (!List.of(states).contains(a.s("status"))) throw Fault.conflict("售后状态已变更");
  }

  @GetMapping("/api/merchant/v1/aftersales")
  Doc shopList(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    var rows =
        db.list("return-owner", owner).stream().map(r -> read(r.s("owner"), r.s("as_no"))).toList();
    return Backoffice.page(rows, page, size).with("counts", d());
  }

  @GetMapping("/api/merchant/v1/aftersales/{no}")
  Doc shopRead(@RequestAttribute String owner, @PathVariable String no) {
    return read(db.one("return-owner", owner, no).s("owner"), no);
  }

  @PostMapping("/api/merchant/v1/aftersales/{no}/{action:reject|approve|confirm-return}")
  Doc merchant(
      @RequestAttribute String owner,
      @PathVariable String no,
      @PathVariable String action,
      @RequestBody(required = false) Doc input,
      @RequestHeader("Idempotency-Key") String key) {
    var b = input == null ? d() : input;
    return db.once(
        owner,
        "return/" + no + "/" + action,
        key,
        b,
        () -> {
          String who = db.one("return-owner", owner, no).s("owner");
          var a = read(who, no);
          return switch (action) {
            case "reject" -> {
              require(a, "requested");
              yield step(who, a.with("merchant_claim", b.need("reason")), "rejected", "merchant");
            }
            case "approve" -> {
              require(a, "requested");
              if (a.s("type").equals("refund_only")) {
                restock(a);
                yield step(who, a, "refunded", "merchant");
              }
              yield step(
                  who,
                  a.with("return_address", returnDestination(owner, b)),
                  "returning",
                  "merchant");
            }
            case "confirm-return" -> {
              require(a, "returned");
              if (Boolean.TRUE.equals(b.get("restock"))) restock(a);
              yield step(who, a, "refunded", "merchant");
            }
            default -> throw Fault.missing();
          };
        });
  }

  private String returnDestination(String shop, Doc request) {
    if (!request.containsKey("return_address_id")) return request.need("return_address");
    var a = db.one("return-address", shop, request.need("return_address_id"));
    return String.join(" ", a.s("receiver"), a.s("phone"), a.s("region"), a.s("detail"));
  }

  void restock(Doc a) {
    db.sql.update(
        "update inventory set stock=stock+? where sku=?",
        a.n("quantity"),
        a.obj("line").s("sku_id"));
  }

  @GetMapping("/api/admin/v1/aftersale/arbitrations")
  Doc arbitration(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        ops.all("return").stream().filter(a -> a.s("status").equals("escalated")).toList(),
        page,
        size);
  }

  @PostMapping("/api/admin/v1/aftersale/arbitrations/{no}/ruling")
  Doc ruling(
      @PathVariable String no, @RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "ruling/" + no,
        key,
        b,
        () -> {
          var refs =
              db.sql.queryForList(
                  "select payload from records where kind='return-owner' and id=?",
                  String.class,
                  no);
          if (refs.isEmpty()) throw Fault.missing();
          String who = parse(refs.getFirst()).s("owner");
          var a = read(who, no);
          require(a, "escalated");
          var with = a.with("ruling", b.need("reason"));
          return switch (b.need("decision")) {
            case "merchant" -> step(who, with, "closed", "platform");
            case "buyer_partial", "buyer_full" -> {
              int amount =
                  b.s("decision").equals("buyer_full") ? a.n("amount_cents") : b.n("amount_cents");
              if (amount <= 0 || amount > a.n("amount_cents")) throw Fault.bad("amount_cents");
              if (a.s("type").equals("refund_only")) restock(a);
              yield step(who, with.with("amount_cents", amount), "refunded", "platform");
            }
            default -> throw Fault.bad("decision");
          };
        });
  }
}
