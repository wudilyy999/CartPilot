package cartpilot;

import static cartpilot.Doc.*;

import java.time.Instant;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/campaigns")
class Campaigns {
  final Store db;

  Campaigns(Store db) {
    this.db = db;
  }

  @PostMapping("/coupons")
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "platform-coupon",
        key,
        b,
        () -> {
          String title = Shipping.text(b, "title", 80),
              kind = b.need("kind"),
              from = b.need("valid_from"),
              to = b.need("valid_to");
          int threshold = Shipping.bounded(b, "threshold_cents", 0, 100000000),
              value = b.n("value"),
              total = Shipping.bounded(b, "total", 1, 1000000),
              limit = Shipping.bounded(b, "per_user_limit", 1, total);
          int cap =
              b.containsKey("max_discount_cents")
                  ? Shipping.bounded(b, "max_discount_cents", 0, 100000000)
                  : 0;
          if (!Marketing.time(to).isAfter(Marketing.time(from))
              || !Marketing.time(to).isAfter(Instant.now())) throw Fault.bad("有效期");
          if (!Set.of("full_reduction", "discount").contains(kind)
              || value < 1
              || (kind.equals("full_reduction") ? value > threshold || cap != 0 : value >= 1000))
            throw Fault.bad("优惠规则");
          String id = id();
          var t =
              d(
                  "id",
                  id,
                  "issuer",
                  "platform",
                  "shop_id",
                  "",
                  "shop_name",
                  "平台",
                  "title",
                  title,
                  "kind",
                  kind,
                  "value",
                  kind.equals("discount") ? (Object) (value / 10.0) : value,
                  "rate_permille",
                  kind.equals("discount") ? value : 0,
                  "threshold_cents",
                  threshold,
                  "max_discount_cents",
                  cap,
                  "total",
                  total,
                  "per_user_limit",
                  limit,
                  "status",
                  "draft",
                  "claimed",
                  0,
                  "used",
                  0,
                  "remaining_ratio",
                  1,
                  "valid_from",
                  from,
                  "valid_to",
                  to,
                  "product_ids",
                  List.of(),
                  "operation_id",
                  key);
          if (db.find("campaign-op", "platform_coupon", key).isPresent())
            throw Fault.conflict("创建请求号已使用");
          db.put("template", "platform", id, t);
          db.put("campaign-op", "platform_coupon", key, d("id", id));
          return couponResult(t);
        });
  }

  @PostMapping("/coupons/{id}/activate")
  Doc activate(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "activate-campaign/" + id,
        key,
        d(),
        () -> {
          var t = db.one("template", "platform", id);
          if (!t.s("issuer").equals("platform")) throw Fault.missing();
          if (!Marketing.time(t.s("valid_to")).isAfter(Instant.now()))
            throw Fault.conflict("活动已结束");
          var updated = t.with("status", "active");
          db.put("template", "platform", id, updated);
          return couponResult(updated);
        });
  }

  static Doc couponResult(Doc t) {
    boolean expired = !Marketing.time(t.s("valid_to")).isAfter(Instant.now());
    return d(
        "id",
        t.s("id"),
        "kind",
        "platform_coupon",
        "title",
        t.s("title"),
        "status",
        expired ? "ended" : t.s("status"),
        "operation_id",
        t.s("operation_id"),
        "can_activate",
        !expired && t.s("status").equals("draft"),
        "coupon_rule",
        d(
            "kind",
            t.s("kind"),
            "value",
            t.s("kind").equals("discount") ? t.get("rate_permille") : t.get("value"),
            "threshold_cents",
            t.get("threshold_cents"),
            "max_discount_cents",
            t.get("max_discount_cents")));
  }

  static String phase(String start, String end) {
    var now = Instant.now();
    return !now.isBefore(Marketing.time(end))
        ? "ended"
        : now.isBefore(Marketing.time(start)) ? "scheduled" : "live";
  }

  @GetMapping("/operations/{kind}/{operation}")
  Doc recover(@PathVariable String kind, @PathVariable String operation) {
    var ref = db.one("campaign-op", kind, operation);
    if (kind.equals("platform_coupon"))
      return couponResult(db.one("template", "platform", ref.s("id")));
    if (!kind.equals("flash_session")) throw Fault.missing();
    var s = db.one("flash-session", "platform", ref.s("id"));
    return d(
        "id",
        s.s("id"),
        "kind",
        kind,
        "title",
        s.s("title"),
        "operation_id",
        operation,
        "status",
        phase(s.s("starts_at"), s.s("ends_at")));
  }

  @GetMapping
  Doc list(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size) {
    var rows = new ArrayList<Doc>();
    for (var t : db.list("template", "platform"))
      if (t.s("issuer").equals("platform")) {
        var summary = couponResult(t);
        rows.add(
            summary.with(
                "period",
                d("from", t.s("valid_from"), "to", t.s("valid_to")),
                "template_status",
                summary.s("status"),
                "status",
                t.s("status").equals("draft")
                    ? "scheduled"
                    : phase(t.s("valid_from"), t.s("valid_to")),
                "metrics",
                List.of(
                    d("label", "已领取", "value", t.s("claimed")),
                    d("label", "已使用", "value", t.s("used")))));
      }
    int coupons = rows.size();
    for (var s : db.list("flash-session", "platform"))
      rows.add(
          d(
              "id",
              s.s("id"),
              "kind",
              "flash_session",
              "title",
              s.s("title"),
              "period",
              d("from", s.s("starts_at"), "to", s.s("ends_at")),
              "status",
              phase(s.s("starts_at"), s.s("ends_at")),
              "warmup",
              s.s("warmup"),
              "metrics",
              List.of()));
    rows.sort(Comparator.comparing((Doc r) -> r.obj("period").s("from")).reversed());
    return Backoffice.page(rows, page, size)
        .with("coupon_total", coupons, "flash_total", rows.size() - coupons);
  }
}
