package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.time.format.DateTimeParseException;
import java.time.temporal.ChronoUnit;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/merchant/v1/data")
class ShopAnalytics {
  static final ZoneId ZONE = ZoneId.of("Asia/Shanghai");
  static final Map<String, String> SOURCES =
      Map.of(
          "search",
          "搜索",
          "feed",
          "推荐流",
          "shop",
          "店铺页",
          "flash",
          "活动会场",
          "assistant",
          "助手推荐",
          "direct",
          "直接或其他");
  final Backoffice office;

  ShopAnalytics(Backoffice office) {
    this.office = office;
  }

  static LocalDate day(String instant) {
    return Instant.parse(instant).atZone(ZONE).toLocalDate();
  }

  record Range(LocalDate first, LocalDate last) {
    boolean contains(LocalDate day) {
      return !day.isBefore(first) && !day.isAfter(last);
    }

    static Range of(String from, String to) {
      try {
        LocalDate today = LocalDate.now(ZONE),
            last = to.isBlank() ? today : LocalDate.parse(to),
            first = from.isBlank() ? last.minusDays(29) : LocalDate.parse(from);
        if (last.isAfter(today)
            || first.isAfter(last)
            || ChronoUnit.DAYS.between(first, last) >= 92) throw Fault.bad("日期范围");
        return new Range(first, last);
      } catch (DateTimeParseException e) {
        throw Fault.bad("日期");
      }
    }
  }

  // 与访问历史分开保存汇总，清除个人浏览记录不会回滚已经发生的店铺访问。
  static void visit(Store db, String shop, String visitor, String channel) {
    LocalDate day = LocalDate.now(ZONE);
    String bucket = shop + "/" + day;
    if (db.find("visit-unique", bucket, visitor).isPresent()) return;
    String source = SOURCES.containsKey(channel) ? channel : "direct";
    db.put("visit-unique", bucket, visitor, d());
    var counts =
        db.find("visit-sources", shop, day.toString())
            .orElse(d("date", day.toString(), "sources", d()));
    var sources = counts.obj("sources");
    sources.merge(source, 1, (a, b) -> ((Number) a).longValue() + 1);
    db.put("visit-sources", shop, day.toString(), counts.with("sources", sources));
  }

  static class Totals {
    long pay, orders, visitors, refund;

    Doc toDoc() {
      return d(
          "pay_cents",
          pay,
          "orders",
          orders,
          "visitors",
          visitors,
          "avg_order_cents",
          orders == 0 ? 0 : Math.round((double) pay / orders),
          "refund_rate",
          fraction(refund, pay));
    }

    void add(Totals other) {
      pay += other.pay;
      orders += other.orders;
      visitors += other.visitors;
      refund += other.refund;
    }
  }

  static Double fraction(long n, long d) {
    return d == 0 ? null : (double) n / d;
  }

  @GetMapping("/trends")
  Doc trends(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String from,
      @RequestParam(defaultValue = "") String to) {
    var range = Range.of(from, to);
    var dates = new TreeMap<LocalDate, Totals>();
    for (LocalDate d = range.first; !d.isAfter(range.last); d = d.plusDays(1))
      dates.put(d, new Totals());
    for (var order : office.shopOrders(owner))
      if (order.containsKey("paid_at")) {
        var total = dates.get(day(order.s("paid_at")));
        if (total != null) {
          total.pay += order.n("pay_cents");
          total.orders++;
        }
      }
    for (var refund : office.all("return")) {
      if (!refund.obj("shop").s("id").equals(owner) || !refund.s("status").equals("refunded"))
        continue;
      var entry = refund.rows("logs").getLast();
      var total = dates.get(day(entry.s("time")));
      if (total != null) total.refund += refund.n("amount_cents");
    }
    var sources = new TreeMap<String, Long>();
    for (var visit : office.db.list("visit-sources", owner)) {
      var total = dates.get(LocalDate.parse(visit.s("date")));
      if (total == null) continue;
      visit
          .obj("sources")
          .forEach(
              (source, count) -> {
                long n = ((Number) count).longValue();
                total.visitors += n;
                sources.merge(source, n, Long::sum);
              });
    }
    var summary = new Totals();
    var rows = new ArrayList<Doc>();
    dates.forEach(
        (date, total) -> {
          rows.add(total.toDoc().with("date", date.toString()));
          summary.add(total);
        });
    var breakdown =
        sources.entrySet().stream()
            .sorted(
                Map.Entry.<String, Long>comparingByValue()
                    .reversed()
                    .thenComparing(Map.Entry.comparingByKey()))
            .map(e -> d("source", SOURCES.get(e.getKey()), "visitors", e.getValue()))
            .toList();
    return d(
        "items",
        rows,
        "sources",
        breakdown,
        "summary",
        summary.toDoc().with("conversion", fraction(summary.orders, summary.visitors)));
  }

  @GetMapping("/product-ranking")
  Doc rank(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String from,
      @RequestParam(defaultValue = "") String to,
      @RequestParam(defaultValue = "pay_cents") String by) {
    var range = Range.of(from, to);
    if (!Set.of("sales", "pay_cents").contains(by)) throw Fault.bad("by");
    var products = new HashMap<String, Doc>();
    for (var order :
        office.shopOrders(owner).stream()
            .filter(o -> o.containsKey("paid_at") && range.contains(day(o.s("paid_at"))))
            .sorted(Comparator.comparing(o -> Instant.parse(o.s("paid_at"))))
            .toList()) {
      for (var line : order.rows("lines")) {
        var row =
            products.computeIfAbsent(
                line.s("product_id"), id -> d("product_id", id, "sales", 0L, "pay_cents", 0L));
        row.put("title", line.s("title"));
        row.put("image", line.s("image"));
        AiMetrics.add(row, "sales", line.n("quantity"));
        AiMetrics.add(row, "pay_cents", line.n("pay_cents"));
      }
    }
    return items(
        products.values().stream()
            .sorted(
                Comparator.comparingLong((Doc d) -> ((Number) d.get(by)).longValue())
                    .reversed()
                    .thenComparing(d -> d.s("product_id")))
            .limit(10)
            .toList());
  }
}
