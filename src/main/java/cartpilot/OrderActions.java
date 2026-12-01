package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/buyer/v1/orders")
class OrderActions {
  final Store db;
  final Trade trade;
  final Backoffice office;

  OrderActions(Store db, Trade trade, Backoffice office) {
    this.db = db;
    this.trade = trade;
    this.office = office;
  }

  @PostMapping("/{no}/remind-ship")
  Doc remind(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "remind-ship/" + no,
        key,
        d(),
        () -> {
          var o = trade.buyerOrder(owner, no);
          if (!o.s("status").equals("paid")) throw Fault.conflict("当前订单不可催发货");
          if (o.containsKey("reminded_at")
              && Instant.parse(o.s("reminded_at")).plus(Duration.ofDays(1)).isAfter(Instant.now()))
            throw new Fault(422, "REMIND_TOO_FREQUENT", "24 小时内已提醒");
          db.put("order", owner, no, o.with("reminded_at", now()));
          office.notify(o.obj("shop").s("id"), "trade", "买家提醒发货", no, "/orders/" + no);
          return d("reminded", true);
        });
  }

  @PostMapping("/{no}/rebuy")
  Doc rebuy(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "rebuy/" + no,
        key,
        d(),
        () -> {
          var o = trade.buyerOrder(owner, no);
          var added = new ArrayList<String>();
          var skipped = new ArrayList<String>();
          for (var l : o.rows("lines")) {
            String sku = l.s("sku_id");
            var offer = trade.line(sku, 1, true);
            int current = db.find("cart", owner, sku).map(c -> c.n("quantity")).orElse(0);
            int quantity = Math.min(l.n("quantity"), offer.n("max_quantity") - current);
            if (quantity <= 0) {
              skipped.add(l.s("title"));
              continue;
            }
            trade.add(owner, sku, quantity);
            added.add(l.s("title"));
          }
          return d("added", added, "skipped", skipped, "count", trade.count(owner).n("count"));
        });
  }

  @DeleteMapping("/{no}")
  @ResponseStatus(org.springframework.http.HttpStatus.NO_CONTENT)
  void hide(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestHeader("Idempotency-Key") String key) {
    db.once(
        owner,
        "hide-order/" + no,
        key,
        d(),
        () -> {
          var o = trade.one(owner, no);
          if (!Set.of("closed", "completed").contains(o.s("status")))
            throw Fault.conflict("只有已完成或已关闭的订单可以删除");
          db.put("order", owner, no, o.with("hidden", true));
          return d();
        });
  }
}
