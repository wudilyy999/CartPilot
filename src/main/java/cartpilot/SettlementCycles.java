package cartpilot;

import static cartpilot.Doc.*;

import java.nio.charset.StandardCharsets;
import java.util.*;
import org.springframework.http.*;
import org.springframework.web.bind.annotation.*;

@RestController
class SettlementCycles {
  final Store db;
  final Backoffice office;

  SettlementCycles(Store db, Backoffice office) {
    this.db = db;
    this.office = office;
  }

  static long amount(Doc row, String key) {
    return ((Number) row.getOrDefault(key, 0)).longValue();
  }

  static Doc line(Doc order) {
    int gross = order.n("pay_cents");
    long refund = amount(order, "refunded_cents");
    return d(
        "order_no",
        order.s("order_no"),
        "completed_at",
        order.s("completed_at"),
        "pay_cents",
        gross,
        "commission_cents",
        amount(order, "commission_cents"),
        "refund_cents",
        refund,
        "subsidy_cents",
        amount(order, "subsidy_cents"),
        "settle_cents",
        gross + amount(order, "subsidy_cents") - refund - amount(order, "commission_cents"));
  }

  static Doc brief(Doc cycle) {
    var result = cycle.with();
    result.remove("lines");
    return result;
  }

  @PostMapping("/api/admin/v1/finance/settlement-cycles")
  Doc generate(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    String shop = b.need("shop_id");
    return db.once(
        owner,
        "generate-cycle",
        key,
        b,
        () -> {
          office.cat.shop(shop);
          Set<String> assigned = new HashSet<>();
          for (var marker : db.list("cycle-order", shop)) assigned.add(marker.s("order_no"));
          var lines =
              office.shopOrders(shop).stream()
                  .filter(
                      order ->
                          order.s("settlement_policy").equals("cycle")
                              && order.s("status").equals("completed")
                              && !order.s("aftersale").equals("in_progress")
                              && !assigned.contains(order.s("order_no")))
                  .map(SettlementCycles::line)
                  .sorted(Comparator.comparing(row -> row.s("order_no")))
                  .limit(1000)
                  .toList();
          if (lines.isEmpty()) throw Fault.conflict("没有可纳入结算的已完成订单");
          long gross = lines.stream().mapToLong(row -> amount(row, "pay_cents")).sum(),
              refund = lines.stream().mapToLong(row -> amount(row, "refund_cents")).sum();
          long commission = lines.stream().mapToLong(row -> amount(row, "commission_cents")).sum();
          long subsidy = lines.stream().mapToLong(row -> amount(row, "subsidy_cents")).sum();
          var dates =
              lines.stream().map(row -> ShopAnalytics.day(row.s("completed_at"))).sorted().toList();
          String id = id();
          var cycle =
              d(
                  "id",
                  id,
                  "shop_id",
                  shop,
                  "period",
                  dates.getFirst() + " — " + dates.getLast(),
                  "order_count",
                  lines.size(),
                  "gross_cents",
                  gross,
                  "refund_cents",
                  refund,
                  "commission_cents",
                  commission,
                  "subsidy_cents",
                  subsidy,
                  "net_cents",
                  gross + subsidy - refund - commission,
                  "status",
                  "pending_review",
                  "created_at",
                  now(),
                  "lines",
                  lines);
          for (var row : lines) {
            String no = row.s("order_no");
            db.put(
                "cycle-order",
                shop,
                no,
                d("order_no", no, "cycle_id", id, "status", "pending_review"));
          }
          db.put("settlement-cycle", shop, id, cycle);
          return brief(cycle);
        });
  }

  @PostMapping("/api/admin/v1/finance/settlement-cycles/{id}/decision")
  Doc decide(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String shop = body.need("shop_id"), decision = body.need("decision");
    if (!Set.of("approve", "reject").contains(decision)
        || (decision.equals("reject") && body.s("reason").isBlank())) throw Fault.bad("审核决定或原因");
    return db.once(
        owner,
        "cycle-decision/" + id,
        key,
        body,
        () -> {
          var cycle = db.one("settlement-cycle", shop, id);
          if (!cycle.s("status").equals("pending_review")) throw Fault.conflict("结算批次已处理");
          String time = now(), state = decision.equals("approve") ? "settled" : "rejected";
          for (var row : cycle.rows("lines")) {
            String no = row.s("order_no");
            var bind = db.one("cycle-order", shop, no);
            if (!bind.s("cycle_id").equals(id)) throw Fault.conflict("订单已分配给另一批次");
            if (decision.equals("reject")) db.del("cycle-order", shop, no);
            else {
              var order = office.trade.one(db.one("order-owner", shop, no).s("owner"), no);
              if (order.s("aftersale").equals("in_progress")
                  || amount(order, "refunded_cents") != amount(row, "refund_cents"))
                throw Fault.conflict("售后状态已变化，请驳回并重新生成结算单");
              db.put(
                  "cycle-order",
                  shop,
                  no,
                  bind.with("status", state, "at", time, "net_cents", row.get("settle_cents")));
            }
          }
          var updated =
              cycle.with(
                  "status",
                  state,
                  "reviewed_at",
                  time,
                  "reviewer",
                  owner,
                  "reason",
                  body.s("reason"),
                  "review_request_id",
                  key);
          if (decision.equals("approve")) updated.put("settled_at", time);
          db.put("settlement-cycle", shop, id, updated);
          db.put("cycle-review", "platform", key, d("shop_id", shop, "id", id));
          return brief(updated);
        });
  }

  @GetMapping("/api/admin/v1/finance/settlement-cycles/operations/{id}")
  Doc review(@PathVariable String id) {
    var ref = db.one("cycle-review", "platform", id);
    return brief(db.one("settlement-cycle", ref.s("shop_id"), ref.s("id")));
  }

  @GetMapping("/api/admin/v1/finance/settlement-cycles")
  Doc cycles(
      @RequestParam(defaultValue = "", name = "shop_id") String shop,
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    var rows =
        (shop.isBlank() ? office.all("settlement-cycle") : db.list("settlement-cycle", shop))
            .stream()
                .filter(row -> status.isBlank() || row.s("status").equals(status))
                .map(SettlementCycles::brief)
                .sorted(Comparator.comparing((Doc row) -> row.s("created_at")).reversed())
                .toList();
    return Backoffice.page(rows, page, size);
  }

  @GetMapping("/api/merchant/v1/finance/statements")
  Doc statements(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return cycles(owner, "", page, size);
  }

  Doc detail(String shop, String id, String after) {
    var cycle = db.one("settlement-cycle", shop, id);
    var rows =
        cycle.rows("lines").stream().filter(row -> row.s("order_no").compareTo(after) > 0).toList();
    var slice = rows.stream().limit(50).toList();
    String cursor = rows.size() > 50 ? slice.getLast().s("order_no") : null;
    return brief(cycle)
        .with(
            "lines",
            slice,
            "items",
            slice,
            "next_cursor",
            cursor,
            "next_order_no",
            cursor,
            "lines_note",
            "明细使用生成结算批次时的订单金额",
            "download_url",
            "/api/merchant/v1/finance/statements/" + id + "/file");
  }

  @GetMapping("/api/admin/v1/finance/settlement-cycles/{id}")
  Doc audit(
      @RequestParam(name = "shop_id") String shop,
      @PathVariable String id,
      @RequestParam(defaultValue = "", name = "after_order_no") String after) {
    return detail(shop, id, after);
  }

  @GetMapping("/api/merchant/v1/finance/statements/{id}")
  Doc statement(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestParam(defaultValue = "") String cursor) {
    return detail(owner, id, cursor);
  }

  @GetMapping("/api/merchant/v1/finance/statements/{id}/file")
  ResponseEntity<byte[]> csv(@RequestAttribute String owner, @PathVariable String id) {
    var cycle = db.one("settlement-cycle", owner, id);
    var text =
        new StringBuilder(
            "\ufefforder_no,pay_cents,commission_cents,refund_cents,subsidy_cents,settle_cents\r\n");
    for (var row : cycle.rows("lines"))
      text.append(
              String.join(
                  ",",
                  row.s("order_no"),
                  row.s("pay_cents"),
                  row.s("commission_cents"),
                  row.s("refund_cents"),
                  String.valueOf(amount(row, "subsidy_cents")),
                  row.s("settle_cents")))
          .append("\r\n");
    return ResponseEntity.ok()
        .header("Content-Disposition", "attachment; filename=\"statement-" + id + ".csv\"")
        .contentType(MediaType.parseMediaType("text/csv;charset=UTF-8"))
        .body(text.toString().getBytes(StandardCharsets.UTF_8));
  }
}
