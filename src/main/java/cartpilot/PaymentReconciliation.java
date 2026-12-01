package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.time.format.DateTimeParseException;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class PaymentReconciliation {
  final Store db;

  PaymentReconciliation(Store db) {
    this.db = db;
  }

  @GetMapping("/api/admin/v1/finance/payment-reconciliation")
  Doc reports(
      @RequestParam(defaultValue = "mockpay_wallet") String channel,
      @RequestParam(name = "business_day", defaultValue = "") String date) {
    if (!channel.matches("[a-z0-9_-]{1,24}")) throw Fault.bad("channel");
    var days =
        db.sql.queryForList(
            "select id from records where kind='reconciliation' and owner=? order by id desc",
            String.class,
            channel);
    String selected = date.isBlank() && !days.isEmpty() ? days.getFirst() : date;
    return d("dates", days, "report", db.find("reconciliation", channel, selected).orElse(null));
  }

  @PostMapping("/api/admin/v1/finance/payment-reconciliation/{reportId}/resolve")
  Doc resolve(
      @RequestAttribute String owner,
      @PathVariable String reportId,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String channel = body.need("channel"),
        day = body.need("business_day"),
        reason = Shipping.text(body, "reason", 500);
    return db.once(
        owner,
        "reconcile-resolve/" + reportId,
        key,
        body,
        () -> {
          var report = db.one("reconciliation", channel, day);
          if (!reportId.equals(report.s("report_id"))) throw Fault.conflict("该日已生成新对账结果，请刷新");
          var differences = report.rows("differences");
          var discrepancy =
              differences.stream()
                  .filter(
                      row ->
                          row.s("payment_no").equals(body.s("payment_no"))
                              && row.s("kind").equals(body.s("kind")))
                  .findFirst()
                  .orElseThrow(Fault::missing);
          if (discrepancy.containsKey("resolved_at")) throw Fault.conflict("差异已核实");
          discrepancy.putAll(d("resolved_by", owner, "resolved_at", now(), "reason", reason));
          return db.put("reconciliation", channel, day, report.with("differences", differences));
        });
  }

  @PostMapping("/api/admin/v1/finance/payment-reconciliation")
  Doc compare(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    LocalDate day;
    try {
      day = LocalDate.parse(body.need("business_day"));
    } catch (DateTimeParseException e) {
      throw Fault.bad("business_day");
    }
    String channel = body.need("channel");
    if (!day.isBefore(LocalDate.now(ShopAnalytics.ZONE))
        || day.getYear() < 1000
        || !channel.matches("[a-z0-9_-]{1,24}")) throw Fault.bad("账单日或通道");
    if (!(body.get("rows") instanceof List<?> input) || input.size() > 3000)
      throw Fault.bad("rows");
    var external = new TreeMap<String, Doc>();
    var channelIds = new HashSet<String>();
    for (var row : body.rows("rows")) {
      String payment = Shipping.text(row, "payment_no", 90),
          transaction = Shipping.text(row, "channel_txn_no", 120);
      if (!channelIds.add(transaction)
          || external.put(payment, row) != null
          || row.n("amount_cents") < 0) throw Fault.bad("重复或无效的通道明细");
    }
    return db.once(
        owner,
        "reconcile-payment-bill",
        key,
        body,
        () -> {
          var differences = new ArrayList<Doc>();
          var missing = new TreeMap<>(external);
          int platformCount = 0;
          for (var payment : db.list("payment", "platform")) {
            if (!channel.equals(payment.getOrDefault("channel", "mockpay_wallet"))
                || !ShopAnalytics.day(payment.s("paid_at")).equals(day)) continue;
            platformCount++;
            String no = payment.s("payment_no");
            int amount = payment.n("amount_cents");
            var match = missing.remove(no);
            var base = d("payment_no", no, "platform_amount_cents", amount);
            if (match == null) differences.add(base.with("kind", "platform_only"));
            else {
              base.put("channel_amount_cents", match.n("amount_cents"));
              if (amount != match.n("amount_cents"))
                differences.add(base.with("kind", "amount_mismatch"));
              if (!payment.s("channel_txn_no").equals(match.s("channel_txn_no")))
                differences.add(base.with("kind", "channel_txn_mismatch"));
            }
            var posting = db.find("payment-posting", "platform", no);
            if (posting.isEmpty()
                || posting.get().n("amount_cents") != amount
                || !posting.get().s("channel").equals(channel)
                || !posting.get().s("trade_no").equals(payment.s("trade_no")))
              differences.add(base.with("kind", "ledger_mismatch"));
          }
          missing.forEach(
              (no, row) ->
                  differences.add(
                      d(
                          "payment_no",
                          no,
                          "kind",
                          "channel_only",
                          "channel_amount_cents",
                          row.n("amount_cents"))));
          differences.sort(
              Comparator.comparing((Doc row) -> row.s("payment_no"))
                  .thenComparing(row -> row.s("kind")));
          var result =
              d(
                  "report_id",
                  id(),
                  "platform_count",
                  platformCount,
                  "channel_count",
                  external.size(),
                  "differences",
                  differences,
                  "business_day",
                  day.toString(),
                  "channel",
                  channel,
                  "checked_at",
                  now());
          db.put("reconciliation", channel, day.toString(), result);
          return result;
        });
  }
}
