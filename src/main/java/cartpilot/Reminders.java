package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/{side:buyer|merchant}/v1/agent")
class Reminders {
  final Store db;
  final Catalog catalog;
  final Backoffice office;

  Reminders(Store db, Catalog catalog, Backoffice office) {
    this.db = db;
    this.catalog = catalog;
    this.office = office;
  }

  Doc enable(String owner, Doc p) {
    if (p.s("rule").equals("logistics_follow"))
      return LogisticsEvents.activate(db, owner, p.need("order_no"), p.need("conversation_id"));
    var sku = catalog.sku(p.s("sku_id"));
    var product = catalog.product(sku.s("product_id"));
    String id = id();
    return db.put(
        "reminder",
        owner,
        id,
        d(
            "id",
            id,
            "sku_id",
            sku.s("id"),
            "kind",
            p.s("rule"),
            "title",
            p.s("title"),
            "rule_label",
            p.s("effect"),
            "threshold",
            p.n("amount"),
            "target",
            d("label", product.s("title"), "image", product.s("image")),
            "status",
            "active",
            "trigger_count",
            0,
            "created_at",
            now(),
            "history",
            List.of()));
  }

  @GetMapping("/automations")
  Doc list(@RequestAttribute String owner) {
    return items(db.list("reminder", owner));
  }

  @PatchMapping("/automations/{id}")
  Doc toggle(@RequestAttribute String owner, @PathVariable String id, @RequestBody Doc b) {
    return db.write(
        () -> {
          var r = db.one("reminder", owner, id);
          if (r.s("status").equals("completed")) throw Fault.conflict("提醒已触发");
          if (!Set.of("active", "paused").contains(b.s("status"))) throw Fault.bad("status");
          return db.put("reminder", owner, id, r.with("status", b.s("status")));
        });
  }

  @DeleteMapping("/automations/{id}")
  void remove(@RequestAttribute String owner, @PathVariable String id) {
    db.write(
        () -> {
          db.one("reminder", owner, id);
          db.del("reminder", owner, id);
          return true;
        });
  }

  @Scheduled(fixedDelay = 15000)
  void deliver() {
    db.write(
        () -> {
          var rows =
              db.sql.query(
                  "select owner,payload from records where kind='reminder'",
                  (r, i) -> Map.entry(r.getString(1), parse(r.getString(2))));
          for (var row : rows) {
            var r = row.getValue();
            if (!r.s("status").equals("active") || r.s("kind").equals("logistics_follow")) continue;
            var sku = catalog.sku(r.s("sku_id"));
            boolean hit =
                switch (r.s("kind")) {
                  case "restock" -> sku.n("stock") > 0;
                  case "price_drop" -> sku.n("price_cents") <= r.n("threshold");
                  default -> false;
                };
            if (!hit) continue;
            String time = now();
            db.put(
                "reminder",
                row.getKey(),
                r.s("id"),
                r.with(
                    "status",
                    "completed",
                    "trigger_count",
                    1,
                    "last_triggered_at",
                    time,
                    "history",
                    List.of(d("time", time, "result", r.s("rule_label")))));
            office.notify(
                row.getKey(),
                "assistant",
                r.s("title"),
                r.s("rule_label"),
                "/p/" + sku.s("product_id"));
          }
          return true;
        });
  }

  @PostMapping("/feedback")
  Doc feedback(@RequestAttribute String owner, @RequestBody Doc b) {
    if (!Set.of("up", "down").contains(b.s("rating"))) throw Fault.bad("rating");
    String mid = b.need("message_id");
    boolean mine =
        db.list("conversation", owner).stream()
            .flatMap(c -> c.rows("messages").stream())
            .anyMatch(m -> m.s("id").equals(mid) && m.s("role").equals("assistant"));
    if (!mine) throw Fault.missing();
    db.put("feedback", owner, mid, d("rating", b.s("rating"), "reason", b.s("reason")));
    return d("accepted", true);
  }
}
