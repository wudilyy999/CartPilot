package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class Withdrawals {
  final Store db;
  final Backoffice office;

  Withdrawals(Store db, Backoffice office) {
    this.db = db;
    this.office = office;
  }

  void context(String shop, String actor, String requestedShop, String requestedStaff) {
    if (!shop.equals(requestedShop) || !actor.equals(requestedStaff))
      throw Fault.conflict("店铺或账号已变更");
  }

  @PostMapping("/api/merchant/v1/finance/withdrawals")
  Doc request(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    context(owner, actor, b.s("shop_id"), b.s("staff_id"));
    return db.once(
        owner,
        "withdraw/" + actor,
        key,
        b,
        () -> {
          int amount = b.n("amount_cents");
          if (amount < 10000) throw Fault.bad("amount_cents");
          long available = ((Number) office.finance(owner).get("available_cents")).longValue();
          if (amount > available) throw Fault.conflict("可提现余额不足");
          String id = id();
          return db.put(
              "withdrawal",
              owner,
              id,
              d(
                  "id",
                  id,
                  "staff_id",
                  actor,
                  "shop_id",
                  owner,
                  "shop_name",
                  office.cat.shop(owner).s("name"),
                  "status",
                  "pending_review",
                  "amount_cents",
                  amount,
                  "available_after_cents",
                  available - amount,
                  "created_at",
                  now(),
                  "bank_masked",
                  "本地模拟通道",
                  "risk_flags",
                  amount >= 1000000 ? List.of("大额提现") : List.of()));
        });
  }

  @GetMapping("/api/merchant/v1/finance/withdrawals/by-request/{key}")
  Doc recover(
      @RequestAttribute String owner,
      @RequestAttribute String actor,
      @PathVariable String key,
      @RequestParam String shop_id,
      @RequestParam String staff_id,
      @RequestParam int amount_cents) {
    context(owner, actor, shop_id, staff_id);
    var receipt = db.one("receipt", owner, key);
    if (!receipt.s("route").equals("withdraw/" + actor)
        && !(receipt.s("route").equals("withdraw") && !actor.startsWith("team-")))
      throw Fault.missing();
    var r = db.one("withdrawal", owner, receipt.obj("result").s("id"));
    if (amount_cents != r.n("amount_cents")) throw Fault.conflict("金额不匹配");
    return r;
  }

  @GetMapping("/api/merchant/v1/finance/withdrawals")
  Doc mine(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(db.list("withdrawal", owner), page, size);
  }

  @GetMapping("/api/admin/v1/finance/withdrawals")
  Doc reviewQueue(
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        office.all("withdrawal").stream()
            .filter(w -> status.isBlank() || status.equals(w.s("status")))
            .toList(),
        page,
        size);
  }

  @GetMapping("/api/admin/v1/finance/withdrawals/operations/{requestId}")
  Doc reviewed(@PathVariable String requestId) {
    var ref = db.one("withdraw-review", "platform", requestId);
    return db.one("withdrawal", ref.s("shop_id"), ref.s("id"));
  }

  @PostMapping("/api/admin/v1/finance/withdrawals/{id}/decision")
  Doc decide(
      @PathVariable String id, @RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "withdraw/" + id,
        key,
        b,
        () -> {
          var w =
              office.all("withdrawal").stream()
                  .filter(r -> id.equals(r.s("id")))
                  .findFirst()
                  .orElseThrow(Fault::missing);
          if (!w.s("status").equals("pending_review")) throw Fault.conflict("提现已处理");
          Doc reviewed =
              switch (b.need("decision")) {
                case "approve" ->
                    w.with(
                        "status",
                        "paid",
                        "paid_at",
                        now(),
                        "payout_no",
                        id(),
                        "channel",
                        "local_simulator");
                case "reject" -> w.with("status", "rejected", "reason", b.need("reason"));
                default -> throw Fault.bad("decision");
              };
          if (db.find("withdraw-review", "platform", key).isPresent())
            throw Fault.conflict("审核请求号已占用");
          db.put("withdraw-review", "platform", key, d("shop_id", w.s("shop_id"), "id", id));
          office.notify(w.s("shop_id"), "system", "提现状态更新", reviewed.s("status"), "/finance");
          return db.put("withdrawal", w.s("shop_id"), id, reviewed.with("reviewed_at", now()));
        });
  }
}
