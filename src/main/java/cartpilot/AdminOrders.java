package cartpilot;

import static cartpilot.Doc.*;

import java.time.Instant;
import java.time.format.DateTimeParseException;
import java.util.*;
import org.springframework.transaction.annotation.Isolation;
import org.springframework.transaction.annotation.Transactional;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1")
class AdminOrders {
  final Backoffice office;
  final Store db;
  final OrderProjection projection;

  AdminOrders(Backoffice office, Store db, OrderProjection projection) {
    this.office = office;
    this.db = db;
    this.projection = projection;
  }

  static Doc row(Doc order) {
    return d(
        "order_no",
        order.s("order_no"),
        "shop_name",
        order.obj("shop").s("name"),
        "shop_id",
        order.obj("shop").s("id"),
        "status",
        order.s("status"),
        "buyer_masked",
        "买家",
        "pay_cents",
        order.n("pay_cents"),
        "created_at",
        order.s("created_at"));
  }

  @Transactional(readOnly = true, isolation = Isolation.REPEATABLE_READ)
  @GetMapping("/orders")
  Doc orders(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size,
      @RequestParam Map<String, String> query) {
    String phone = query.getOrDefault("buyer_phone", ""),
        no = query.getOrDefault("order_no", ""),
        shop = query.getOrDefault("shop_id", "");
    Instant from, to;
    try {
      from =
          query.getOrDefault("from", "").isBlank() ? Instant.MIN : Instant.parse(query.get("from"));
      to = query.getOrDefault("to", "").isBlank() ? Instant.MAX : Instant.parse(query.get("to"));
    } catch (DateTimeParseException invalid) {
      throw Fault.bad("时间区间");
    }
    if (from.isAfter(to)) throw Fault.bad("时间区间");
    if (!phone.isBlank() && !phone.matches("1[0-9]{10}")) throw Fault.bad("buyer_phone");
    if (projection.ready()) {
      String buyer =
          phone.isBlank()
              ? ""
              : db.find("account", "buyer", phone).map(row -> row.s("id")).orElse("unknown");
      return indexed(page, size, no, shop, buyer, from, to)
          .with("shops", shopChoices(), "search_source", "projection");
    }
    List<Doc> candidates;
    if (!phone.isBlank()) {
      if (!phone.matches("1[0-9]{10}")) throw Fault.bad("buyer_phone");
      candidates =
          db.find("account", "buyer", phone)
              .map(p -> db.list("order", p.s("id")))
              .orElse(List.of());
    } else if (!no.isBlank())
      candidates =
          db.sql.query(
              "select payload from records where kind='order' and id=?",
              (r, i) -> parse(r.getString(1)),
              no);
    else candidates = shop.isBlank() ? office.all("order") : office.shopOrders(shop);
    var rows =
        candidates.stream()
            .filter(
                o ->
                    (no.isBlank() || no.equals(o.s("order_no")))
                        && (shop.isBlank() || shop.equals(o.obj("shop").s("id"))))
            .filter(
                o -> {
                  Instant time = Instant.parse(o.s("created_at"));
                  return !time.isBefore(from) && !time.isAfter(to);
                })
            .sorted(
                Comparator.comparing((Doc o) -> Instant.parse(o.s("created_at")))
                    .reversed()
                    .thenComparing(o -> o.s("order_no")))
            .map(AdminOrders::row)
            .toList();
    return Backoffice.page(rows, page, size)
        .with("shops", shopChoices(), "search_source", "primary");
  }

  private List<Doc> shopChoices() {
    return office.cat.allShops().stream()
        .map(s -> d("id", s.s("id"), "name", s.s("name")))
        .toList();
  }

  Doc indexed(
      int requestedPage,
      int requestedSize,
      String no,
      String shop,
      String buyer,
      Instant from,
      Instant to) {
    var where = new StringBuilder(" from order_search where 1=1");
    var args = new ArrayList<Object>();
    if (!no.isBlank()) {
      where.append(" and order_no=?");
      args.add(no);
    }
    if (!shop.isBlank()) {
      where.append(" and shop_id=?");
      args.add(shop);
    }
    if (!buyer.isBlank()) {
      where.append(" and buyer_id=?");
      args.add(buyer);
    }
    try {
      if (!from.equals(Instant.MIN)) {
        where.append(" and (created_ms,created_subms)>=(?,?)");
        args.add(from.toEpochMilli());
        args.add(from.getNano() % 1_000_000);
      }
      if (!to.equals(Instant.MAX)) {
        where.append(" and (created_ms,created_subms)<=(?,?)");
        args.add(to.toEpochMilli());
        args.add(to.getNano() % 1_000_000);
      }
    } catch (ArithmeticException outOfRange) {
      throw Fault.bad("时间范围");
    }
    int page = Math.max(requestedPage, 1), size = Math.clamp(requestedSize, 1, 100);
    long count = db.sql.queryForObject("select count(*)" + where, Long.class, args.toArray());
    args.add(size);
    args.add((long) (page - 1) * size);
    var rows =
        db.sql.query(
            "select summary_json"
                + where
                + " order by created_ms desc,created_subms desc,order_no limit ? offset ?",
            (rs, n) -> parse(rs.getString(1)),
            args.toArray());
    return d("items", rows, "total", count, "page", page, "page_size", size);
  }

  @GetMapping("/orders/{no}")
  Doc detail(@PathVariable String no) {
    var rows =
        db.sql.query(
            "select owner,payload from records where kind='order' and id=?",
            (r, i) -> Map.entry(r.getString(1), parse(r.getString(2))),
            no);
    if (rows.size() != 1) throw Fault.missing();
    var order = rows.getFirst().getValue();
    var refunds = new ArrayList<Doc>();
    var amounts = new HashMap<String, Long>();
    for (var request : db.list("return", rows.getFirst().getKey()))
      if (no.equals(request.s("order_no"))) {
        refunds.add(
            d(
                "as_no",
                request.s("as_no"),
                "status",
                request.s("status"),
                "amount_cents",
                request.n("amount_cents")));
        if (request.s("status").equals("refunded"))
          amounts.merge(request.obj("line").s("id"), (long) request.n("amount_cents"), Long::sum);
      }
    var lines =
        order.rows("lines").stream()
            .map(
                l ->
                    d(
                        "title",
                        l.s("title"),
                        "image",
                        l.s("image"),
                        "spec_label",
                        l.s("spec_label"),
                        "quantity",
                        l.n("quantity"),
                        "price_cents",
                        l.n("price_cents"),
                        "pay_cents",
                        l.n("pay_cents"),
                        "refunded_cents",
                        amounts.getOrDefault(l.s("id"), 0L)))
            .toList();
    var price = order.obj("price");
    return row(order)
        .with(
            "trade_no",
            order.s("trade_no"),
            "lines",
            lines,
            "region",
            order.obj("address").s("region"),
            "items_cents",
            price.n("items_cents"),
            "discount_cents",
            price.n("shop_discount_cents") + price.n("platform_discount_cents"),
            "platform_subsidy_cents",
            price.n("platform_discount_cents"),
            "shipping_cents",
            price.n("shipping_cents"),
            "commission_cents",
            SettlementCycles.amount(order, "commission_cents"),
            "timeline",
            order.rows("timeline"),
            "shipment",
            order.get("shipment"),
            "aftersales",
            refunds,
            "aftersale_status",
            order.s("aftersale"));
  }

  @GetMapping("/finance/shops/{id}/accounts/{type}")
  Doc balance(@PathVariable String id, @PathVariable String type) {
    if (!Set.of("merchant_available", "merchant_frozen", "merchant_pending").contains(type))
      throw Fault.bad("type");
    office.cat.shop(id);
    String key = type.substring("merchant_".length()) + "_cents";
    return d(
        "id",
        id + "/" + type,
        "shop_id",
        id,
        "type",
        type,
        "balance_cents",
        office.finance(id).get(key));
  }

  @GetMapping("/finance/payments/{no}")
  Doc payment(@PathVariable String no) {
    return db.find("payment", "platform", no)
        .orElseGet(
            () -> {
              var trade =
                  office.all("trade").stream()
                      .filter(t -> no.equals(t.s("payment_no")))
                      .findFirst()
                      .orElseThrow(Fault::missing);
              return d(
                  "payment_no",
                  no,
                  "trade_no",
                  trade.s("trade_no"),
                  "status",
                  trade.s("status"),
                  "amount_cents",
                  trade.n("pay_cents"),
                  "paid_at",
                  trade.get("paid_at"));
            });
  }
}
