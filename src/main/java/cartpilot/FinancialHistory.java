package cartpilot;

import static cartpilot.Doc.*;

import java.time.Instant;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class FinancialHistory {
  final Backoffice office;
  final Store db;

  FinancialHistory(Backoffice office, Store db) {
    this.office = office;
    this.db = db;
  }

  record Entry(
      String id,
      Instant time,
      String type,
      String account,
      String business,
      long amount,
      String description) {
    Doc view(long balance) {
      return d(
          "id",
          id,
          "time",
          time.toString(),
          "type",
          type,
          "account",
          account,
          "biz_no",
          business,
          "amount_cents",
          amount,
          "balance_after_cents",
          balance,
          "description",
          description);
    }
  }

  private void entry(
      List<Entry> rows,
      String instant,
      String type,
      String account,
      String business,
      long cents,
      String memo) {
    if (cents != 0)
      rows.add(
          new Entry(
              business + "/" + type + "/" + account + "/" + Long.signum(cents),
              Instant.parse(instant),
              type,
              account,
              business,
              cents,
              memo));
  }

  List<Doc> entries(String shop) {
    var entries = new ArrayList<Entry>();
    Map<String, Doc> assignments = new HashMap<>();
    for (var marker : db.list("cycle-order", shop))
      if (marker.s("status").equals("settled")) assignments.put(marker.s("order_no"), marker);
    var refunds = new HashMap<String, List<Doc>>();
    for (var refund : office.all("return"))
      if (refund.s("status").equals("refunded") && refund.obj("shop").s("id").equals(shop))
        refunds.computeIfAbsent(refund.s("order_no"), unused -> new ArrayList<>()).add(refund);
    for (var order : office.shopOrders(shop)) {
      if (!order.containsKey("paid_at")) continue;
      String no = order.s("order_no");
      int pay = order.n("pay_cents");
      entry(entries, order.s("paid_at"), "order_settle", "pending", no, pay, "订单已支付");
      var settled = assignments.get(no);
      String at = settled == null ? "" : settled.s("at");
      if (!order.s("settlement_policy").equals("cycle") && order.s("status").equals("completed"))
        at = order.s("completed_at");
      long fee = SettlementCycles.amount(order, "commission_original_cents");
      entry(entries, order.s("paid_at"), "commission", "pending", no, -fee, "下单费率计提佣金");
      long subsidy = SettlementCycles.amount(order, "subsidy_original_cents");
      entry(entries, order.s("paid_at"), "subsidy", "pending", no, subsidy, "平台活动补贴");
      long transfer = pay + subsidy - fee;
      for (var refund : refunds.getOrDefault(no, List.of())) {
        String refundedAt = refund.rows("logs").getLast().s("time");
        boolean beforeSettlement =
            at.isBlank() || Instant.parse(refundedAt).isBefore(Instant.parse(at));
        int cents = refund.n("amount_cents");
        long returnedFee = SettlementCycles.amount(refund, "commission_return_cents");
        long returnedSubsidy = SettlementCycles.amount(refund, "subsidy_return_cents");
        entry(
            entries,
            refundedAt,
            "subsidy",
            beforeSettlement ? "pending" : "available",
            refund.s("as_no"),
            -returnedSubsidy,
            "退回平台补贴");
        if (beforeSettlement) transfer -= cents + returnedSubsidy - returnedFee;
        entry(
            entries,
            refundedAt,
            "commission",
            beforeSettlement ? "pending" : "available",
            refund.s("as_no"),
            returnedFee,
            "退款冲回佣金");
        entry(
            entries,
            refundedAt,
            "refund",
            beforeSettlement ? "pending" : "available",
            refund.s("as_no"),
            -cents,
            "售后退款");
      }
      if (!at.isBlank()) {
        if (settled != null) transfer = SettlementCycles.amount(settled, "net_cents");
        entry(entries, at, "settlement", "pending", no, -transfer, "结算转出");
        entry(entries, at, "settlement", "available", no, transfer, "结算转入");
      }
    }
    for (var withdrawal : db.list("withdrawal", shop)) {
      String id = withdrawal.s("id"), time = withdrawal.s("created_at");
      int cents = withdrawal.n("amount_cents");
      entry(entries, time, "withdraw", "available", id, -cents, "提现申请冻结");
      entry(entries, time, "withdraw", "frozen", id, cents, "待提现审核");
      switch (withdrawal.s("status")) {
        case "paid" ->
            entry(entries, withdrawal.s("paid_at"), "withdraw", "frozen", id, -cents, "本地付款已完成");
        case "rejected" -> {
          String reviewed = (String) withdrawal.getOrDefault("reviewed_at", time);
          entry(entries, reviewed, "withdraw_return", "frozen", id, -cents, "审核驳回解冻");
          entry(entries, reviewed, "withdraw_return", "available", id, cents, "退回可提现余额");
        }
      }
    }
    entries.sort(Comparator.comparing(Entry::time).thenComparing(Entry::id));
    var balances = new HashMap<String, Long>();
    var ledger = new ArrayList<Doc>();
    for (var entry : entries)
      ledger.add(entry.view(balances.merge(entry.account, entry.amount, Long::sum)));
    Collections.reverse(ledger);
    return ledger;
  }

  @GetMapping("/api/merchant/v1/finance/ledger")
  Doc ledger(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String type,
      @RequestParam(defaultValue = "") String cursor,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    if (size < 1 || size > 100) throw Fault.bad("page_size");
    var rows =
        entries(owner).stream()
            .filter(row -> type.isBlank() || row.s("type").equals(type))
            .toList();
    int start = 0;
    if (!cursor.isBlank()) {
      while (start < rows.size() && !rows.get(start).s("id").equals(cursor)) start++;
      if (start == rows.size()) throw Fault.bad("cursor");
      start++;
    }
    var slice = rows.subList(start, Math.min(rows.size(), start + size));
    boolean more = start + slice.size() < rows.size();
    return items(slice)
        .with("has_more", more, "next_cursor", more ? slice.getLast().s("id") : null);
  }
}
