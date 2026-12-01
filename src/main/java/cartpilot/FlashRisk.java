package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1")
class FlashRisk {
  final Store db;

  FlashRisk(Store db) {
    this.db = db;
  }

  private static final String RULE = "flash_user_frequency", LIMIT = "flash_checkout";

  private static Doc initialRule() {
    return d(
        "key",
        RULE,
        "label",
        "账号抢购频率",
        "description",
        "同一账号在一个自然分钟内的秒杀申请和提交请求数",
        "enabled",
        true,
        "threshold",
        60,
        "unit",
        "次/分钟",
        "updated_by",
        "默认配置",
        "updated_at",
        null);
  }

  private static Doc initialLimit() {
    return d(
        "key",
        LIMIT,
        "label",
        "抢购请求限流",
        "scope",
        "user",
        "window",
        "1m",
        "limit",
        120,
        "updated_by",
        "默认配置",
        "updated_at",
        null);
  }

  String check(String user, String device, String ip) {
    return db.write(
        () -> {
          Instant now = Instant.now();
          for (var candidate : Map.of("user", user, "device", device, "ip", ip).entrySet()) {
            var blocked = db.find("risk-target", candidate.getKey(), candidate.getValue());
            if (blocked.isPresent()) {
              var item = blocked.get();
              if (item.s("expires_at").isBlank()
                  || Instant.parse(item.s("expires_at")).isAfter(now)) return "BLOCKED";
              db.del("risk-target", candidate.getKey(), candidate.getValue());
              db.del("risk-block", "platform", item.s("id"));
            }
          }
          long minute = now.getEpochSecond() / 60;
          var counter =
              db.find("flash-frequency", "platform", user)
                  .filter(c -> Long.toString(minute).equals(c.s("minute")))
                  .orElse(d("minute", minute, "count", 0));
          int used = counter.n("count") + 1;
          counter.put("count", used);
          var rule = db.find("risk-rule", "platform", RULE).orElseGet(FlashRisk::initialRule);
          boolean frequent = Boolean.TRUE.equals(rule.get("enabled")) && used > rule.n("threshold");
          if (frequent && !counter.containsKey("event")) {
            String id = id();
            db.put(
                "risk-event",
                "platform",
                id,
                d(
                    "id",
                    id,
                    "type",
                    "flash_script",
                    "kind",
                    "user",
                    "subject",
                    user,
                    "score",
                    Math.min(100, used),
                    "time",
                    now.toString(),
                    "detail",
                    "本分钟抢购请求达到 " + used + " 次，超过配置阈值 " + rule.n("threshold"),
                    "status",
                    "open"));
            counter.put("event", id);
          }
          db.put("flash-frequency", "platform", user, counter);
          var limit = db.find("ops-rate", "platform", LIMIT).orElseGet(FlashRisk::initialLimit);
          if (used > limit.n("limit")) return "RATE_LIMITED";
          return frequent ? "RISK_THROTTLED" : "OK";
        });
  }

  @GetMapping("/risk/rules")
  Doc rules() {
    return items(List.of(db.find("risk-rule", "platform", RULE).orElseGet(FlashRisk::initialRule)));
  }

  @PutMapping("/risk/rules/{id}")
  Doc rule(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    if (!id.equals(RULE)) throw Fault.missing();
    if (!(b.get("enabled") instanceof Boolean)) throw Fault.bad("enabled");
    int threshold = Shipping.bounded(b, "threshold", 1, 1000000);
    return db.once(
        owner,
        "risk-rule/" + id,
        key,
        b,
        () ->
            db.put(
                "risk-rule",
                "platform",
                id,
                initialRule()
                    .with(
                        "threshold",
                        threshold,
                        "enabled",
                        b.get("enabled"),
                        "updated_by",
                        owner,
                        "updated_at",
                        now())));
  }

  @GetMapping("/ops/rate-limits")
  Doc limits() {
    return items(
        List.of(db.find("ops-rate", "platform", LIMIT).orElseGet(FlashRisk::initialLimit)));
  }

  @PutMapping("/ops/rate-limits/{id}")
  Doc limit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    if (!id.equals(LIMIT)) throw Fault.missing();
    int limit = Shipping.bounded(b, "limit", 1, 1000000);
    String reason = Shipping.text(b, "reason", 300);
    return db.once(
        owner,
        "ops-rate/" + id,
        key,
        b,
        () ->
            db.put(
                "ops-rate",
                "platform",
                id,
                initialLimit()
                    .with(
                        "limit",
                        limit,
                        "reason",
                        reason,
                        "updated_by",
                        owner,
                        "updated_at",
                        now())));
  }

  @GetMapping("/risk/events")
  Doc events(
      @RequestParam(defaultValue = "") String type,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size) {
    return Backoffice.page(
        db.list("risk-event", "platform").stream()
            .filter(e -> type.isBlank() || e.s("type").equals(type))
            .sorted(Comparator.comparing((Doc e) -> e.s("time")).reversed())
            .toList(),
        page,
        size);
  }

  @PostMapping("/risk/events/{id}/dismiss")
  Doc dismiss(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "risk-dismiss/" + id,
        key,
        b,
        () -> {
          var event = db.one("risk-event", "platform", id);
          if (!event.s("status").equals("open")) throw Fault.conflict("事件已处理");
          return db.put(
              "risk-event",
              "platform",
              id,
              event.with(
                  "status",
                  "dismissed",
                  "reason",
                  Shipping.text(b, "reason", 300),
                  "handled_by",
                  owner,
                  "handled_at",
                  now()));
        });
  }

  @GetMapping("/risk/blocklist")
  Doc blocks() {
    Instant at = Instant.now();
    return items(
        db.list("risk-block", "platform").stream()
            .filter(
                b -> b.s("expires_at").isBlank() || Instant.parse(b.s("expires_at")).isAfter(at))
            .toList());
  }

  @PostMapping("/risk/blocklist")
  Doc add(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "risk-block",
        key,
        b,
        () -> {
          String kind = b.need("kind"),
              value = Shipping.text(b, "value", 100),
              reason = Shipping.text(b, "reason", 300);
          if (!Set.of("user", "device", "ip").contains(kind)) throw Fault.bad("kind");
          if (kind.equals("ip")) {
            try {
              if (!value.matches("[0-9.]+|[0-9a-fA-F]*:[0-9a-fA-F:]+")) throw Fault.bad("IP");
              value = java.net.InetAddress.getByName(value).getHostAddress();
            } catch (java.net.UnknownHostException invalid) {
              throw Fault.bad("IP");
            }
          }
          String expiry = b.s("expires_at");
          if (!expiry.isBlank() && !Marketing.time(expiry).isAfter(Instant.now()))
            throw Fault.bad("expires_at");
          var existing = db.find("risk-target", kind, value);
          if (existing.isPresent()) {
            var old = existing.get();
            if (old.s("expires_at").isBlank()
                || Marketing.time(old.s("expires_at")).isAfter(Instant.now()))
              throw Fault.conflict("对象已在限制列表");
            db.del("risk-block", "platform", old.s("id"));
          }
          if (!b.s("event_id").isBlank()) {
            var event = db.one("risk-event", "platform", b.s("event_id"));
            if (!event.s("status").equals("open")
                || !event.s("subject").equals(value)
                || !event.s("kind").equals(kind)) throw Fault.conflict("事件或对象不匹配");
            db.put("risk-event", "platform", event.s("id"), event.with("status", "blocked"));
          }
          String id = id();
          var entry =
              d(
                  "id",
                  id,
                  "kind",
                  kind,
                  "value",
                  value,
                  "reason",
                  reason,
                  "expires_at",
                  expiry.isBlank() ? null : expiry,
                  "created_by",
                  owner,
                  "created_at",
                  now());
          db.put("risk-target", kind, value, entry);
          return db.put("risk-block", "platform", id, entry);
        });
  }

  @DeleteMapping("/risk/blocklist/{id}")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void remove(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestHeader("Idempotency-Key") String key) {
    db.once(
        owner,
        "unblock/" + id,
        key,
        d(),
        () -> {
          var b = db.one("risk-block", "platform", id);
          db.del("risk-target", b.s("kind"), b.s("value"));
          db.del("risk-block", "platform", id);
          return d("removed", true);
        });
  }
}
