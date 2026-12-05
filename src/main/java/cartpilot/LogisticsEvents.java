package cartpilot;

import static cartpilot.Doc.*;

import jakarta.servlet.http.HttpServletRequest;
import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.time.*;
import java.util.*;
import javax.crypto.*;
import javax.crypto.spec.SecretKeySpec;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;

/** 承运商签名事实、买家授权和通知消费分别持久化；模型不参与物流事实判断。 */
@RestController
class LogisticsEvents {
  private final Store db;
  private final Backoffice office;
  private final String secret;
  private final int batch;

  LogisticsEvents(
      Store db,
      Backoffice office,
      @Value("${CARTPILOT_CARRIER_SECRET:}") String secret,
      @Value("${cartpilot.logistics.batch-size:100}") int batch) {
    this.db = db;
    this.office = office;
    this.secret = secret;
    if (batch < 1 || batch > 1000) throw new IllegalArgumentException("物流批次范围 1–1000");
    this.batch = batch;
  }

  static String signature(String secret, String timestamp, byte[] body) {
    try {
      Mac mac = Mac.getInstance("HmacSHA512");
      mac.init(new SecretKeySpec(secret.getBytes(StandardCharsets.UTF_8), "HmacSHA512"));
      mac.update((timestamp + "\n").getBytes(StandardCharsets.US_ASCII));
      return HexFormat.of().formatHex(mac.doFinal(body));
    } catch (GeneralSecurityException e) {
      throw new IllegalStateException(e);
    }
  }

  @PostMapping("/callbacks/logistics/{carrier}")
  Doc callback(
      @PathVariable String carrier,
      @RequestHeader(name = "X-Carrier-Timestamp", defaultValue = "") String timestamp,
      @RequestHeader(name = "X-Carrier-Signature", defaultValue = "") String supplied,
      HttpServletRequest request)
      throws IOException {
    if (request.getContentLengthLong() > 8192) throw Fault.bad("物流报文过大");
    return receive(carrier, timestamp, supplied, request.getInputStream().readNBytes(8193));
  }

  Doc receive(String carrier, String timestamp, String supplied, byte[] bytes) {
    if (secret.length() < 16) throw new Fault(503, "CARRIER_DISABLED", "承运商回调尚未配置");
    if (!carrier.matches("[A-Za-z0-9_-]{1,40}") || bytes.length > 8192) throw Fault.bad("物流报文");
    long seconds;
    try {
      seconds = Long.parseLong(timestamp);
    } catch (NumberFormatException e) {
      throw signatureError();
    }
    long now = Instant.now().getEpochSecond();
    if (seconds < now - 300 || seconds > now + 30 || !supplied.matches("[0-9a-fA-F]{128}"))
      throw signatureError();
    if (!MessageDigest.isEqual(
        HexFormat.of().parseHex(supplied),
        HexFormat.of().parseHex(signature(secret, timestamp, bytes)))) throw signatureError();
    Doc body;
    try {
      body = Doc.JSON.readValue(bytes, Doc.class);
    } catch (IOException | RuntimeException e) {
      throw Fault.bad("物流报文");
    }
    if (body == null) throw Fault.bad("物流报文");
    String event = body.need("event_id"),
        no = body.need("order_no"),
        waybill = body.need("waybill_no"),
        status = body.need("status");
    if (!event.matches("[A-Za-z0-9_-]{1,80}")
        || no.length() > 160
        || waybill.length() > 80
        || !Set.of("exception", "in_transit", "delivered").contains(status))
      throw Fault.bad("物流事件");
    String description = Shipping.text(body, "description", 200);
    Instant occurred = Marketing.time(body.need("occurred_at"));
    if (occurred.isAfter(Instant.now().plusSeconds(30))) throw Fault.bad("occurred_at");
    String key = carrier + ":" + event;
    return db.once(
        "carrier/" + carrier,
        "logistics",
        event,
        body,
        () -> {
          var rows =
              db.sql.query(
                  "select owner,payload from records where kind='order' and id=?",
                  (r, n) -> Map.entry(r.getString(1), parse(r.getString(2))),
                  no);
          if (rows.size() != 1) throw Fault.missing();
          String buyer = rows.getFirst().getKey();
          var order = rows.getFirst().getValue();
          var shipment = order.obj("shipment");
          if (shipment == null
              || !carrier.equals(shipment.s("carrier"))
              || !waybill.equals(shipment.s("waybill_no"))) throw Fault.conflict("运单与订单不匹配");
          if (occurred.isBefore(Instant.parse(order.s("shipped_at")))) throw Fault.bad("事件早于发货");
          var events = shipment.rows("events");
          if (events.size() >= 256) throw Fault.conflict("运单事件已达上限");
          events.add(
              d(
                  "event_id",
                  key,
                  "time",
                  occurred.toString(),
                  "status",
                  status,
                  "description",
                  description));
          var latest = shipment.s("last_event_at");
          boolean newer = latest.isBlank() || !occurred.isBefore(Instant.parse(latest));
          var updated = shipment.with("events", events);
          if (newer)
            updated =
                updated.with(
                    "last_event_at",
                    occurred.toString(),
                    "last_event_id",
                    key,
                    "last_status",
                    status);
          if (status.equals("delivered")) updated.put("delivered_at", occurred.toString());
          db.put("order", buyer, no, order.with("shipment", updated));
          db.put(
              "logistics-event",
              "platform",
              key,
              body.with(
                  "event_key", key, "carrier", carrier, "buyer", buyer, "accepted_at", Doc.now()));
          long ms = System.currentTimeMillis();
          db.sql.update(
              "insert into"
                  + " logistics_outbox(event_key,buyer_id,order_no,delivery_state,attempts,created_ms,due_ms)"
                  + " values(?,?,?,'pending',0,?,?)",
              key,
              buyer,
              no,
              ms,
              ms);
          if (status.equals("delivered")) completeFollow(db, buyer, no);
          return d("accepted", true, "event_key", key);
        });
  }

  private static Fault signatureError() {
    return new Fault(401, "CARRIER_SIGNATURE", "承运商签名无效或已过期");
  }

  @PostMapping("/api/buyer/v1/orders/{no}/logistics-follow")
  Doc follow(
      @RequestAttribute String owner,
      @PathVariable String no,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    if (!Boolean.TRUE.equals(body.get("enabled"))) throw Fault.bad("需要明确开启物流跟进");
    return db.once(owner, "logistics-follow/" + no, key, body, () -> activate(db, owner, no, null));
  }

  static Doc eligible(Store db, String owner, String no) {
    var order = db.one("order", owner, no);
    var shipment = order.obj("shipment");
    if (!order.s("status").equals("shipped")
        || shipment == null
        || shipment.containsKey("delivered_at")) throw Fault.conflict("订单当前无需跟进");
    return order;
  }

  /** 页面明确开启与助手提案获批走同一授权边界；助手通知沿用发起提案的会话。 */
  static Doc activate(Store db, String owner, String no, String conversationId) {
    return db.write(
        () -> {
          var order = eligible(db, owner, no);
          var existing = db.find("logistics-watch", owner, no);
          if (existing.isPresent()) {
            var rule = db.find("reminder", owner, existing.get().s("reminder_id"));
            if (rule.isPresent()) return rule.get();
          }
          String rid = id(), cid = conversationId == null ? id() : conversationId;
          if (conversationId == null)
            db.put(
                "conversation",
                owner,
                cid,
                d(
                    "id",
                    cid,
                    "title",
                    "订单物流跟进",
                    "messages",
                    List.of(),
                    "preview",
                    "",
                    "updated_at",
                    Doc.now()));
          else db.one("conversation", owner, cid);
          var rule =
              db.put(
                  "reminder",
                  owner,
                  rid,
                  d(
                      "id",
                      rid,
                      "kind",
                      "logistics_follow",
                      "sku_id",
                      order.rows("lines").getFirst().s("sku_id"),
                      "order_no",
                      no,
                      "conversation_id",
                      cid,
                      "title",
                      "物流异常提醒",
                      "rule_label",
                      "物流异常时通知",
                      "status",
                      "active",
                      "trigger_count",
                      0,
                      "created_at",
                      Doc.now(),
                      "history",
                      List.of(),
                      "target",
                      d("label", no, "image", order.rows("lines").getFirst().s("image"))));
          db.put("logistics-watch", owner, no, d("reminder_id", rid));
          return rule;
        });
  }

  static void completeFollow(Store db, String buyer, String no) {
    db.find("logistics-watch", buyer, no)
        .flatMap(w -> db.find("reminder", buyer, w.s("reminder_id")))
        .ifPresent(r -> db.put("reminder", buyer, r.s("id"), r.with("status", "completed")));
  }

  @Scheduled(
      fixedDelayString = "${cartpilot.logistics.poll-ms:1000}",
      initialDelayString = "${cartpilot.logistics.poll-ms:1000}")
  void drain() {
    var keys =
        db.sql.queryForList(
            "select event_key from logistics_outbox where delivery_state='pending' and due_ms<=?"
                + " order by due_ms,event_key limit ?",
            String.class,
            System.currentTimeMillis(),
            batch);
    for (String key : keys) deliver(key);
  }

  boolean deliver(String key) {
    try {
      return db.write(
          () -> {
            var pending =
                db.sql.queryForList(
                    "select buyer_id,order_no from logistics_outbox where event_key=? and"
                        + " delivery_state='pending' and due_ms<=?",
                    key,
                    System.currentTimeMillis());
            if (pending.isEmpty()) return true;
            var event = db.one("logistics-event", "platform", key);
            String buyer = event.s("buyer"), no = event.s("order_no");
            var order = db.one("order", buyer, no);
            var shipment = order.obj("shipment");
            var rule =
                db.find("logistics-watch", buyer, no)
                    .flatMap(w -> db.find("reminder", buyer, w.s("reminder_id")));
            String reason = "";
            if (!order.s("status").equals("shipped") || shipment.containsKey("delivered_at")) {
              completeFollow(db, buyer, no);
              reason = "terminal";
            } else if (!event.s("status").equals("exception")) reason = "normal";
            else if (!key.equals(shipment.s("last_event_id"))) reason = "superseded";
            else if (rule.isEmpty()) reason = "no_follow";
            else if (!rule.get().s("status").equals("active")) reason = "inactive";
            String day = LocalDate.now(ZoneId.of("Asia/Shanghai")).toString();
            int used = db.find("logistics-count", buyer, day).map(c -> c.n("used")).orElse(0);
            if (reason.isEmpty() && used >= 20) reason = "daily_limit";
            String message = "";
            if (reason.isEmpty()) {
              var r = rule.orElseThrow();
              String cid = r.s("conversation_id");
              // 删除会话代表撤销其上下文，旧事件不能重建已删除会话。
              var conversation = db.find("conversation", buyer, cid);
              if (conversation.isEmpty()) reason = "conversation_deleted";
              else {
                String title = "订单 " + no + " 物流异常", body = event.s("description");
                var notice =
                    office.notify(buyer, "assistant", title, body, "/agent?conversation=" + cid);
                message = notice.s("id");
                var history = r.rows("history");
                history.add(
                    d("event_key", key, "message_id", message, "time", Doc.now(), "result", body));
                db.put(
                    "reminder",
                    buyer,
                    r.s("id"),
                    r.with(
                        "trigger_count",
                        r.n("trigger_count") + 1,
                        "history",
                        history,
                        "last_triggered_at",
                        Doc.now()));
                var messages = conversation.get().rows("messages");
                messages.add(
                    d(
                        "id",
                        message,
                        "role",
                        "assistant",
                        "content",
                        title + "：" + body,
                        "event_key",
                        key,
                        "created_at",
                        Doc.now()));
                db.put(
                    "conversation",
                    buyer,
                    cid,
                    conversation
                        .get()
                        .with("messages", messages, "preview", title, "updated_at", Doc.now()));
                db.put("logistics-count", buyer, day, d("used", used + 1));
              }
            }
            db.sql.update(
                "update logistics_outbox set"
                    + " delivery_state=?,attempts=attempts+1,finished_ms=?,message_id=?,reason=?"
                    + " where event_key=?",
                reason.isEmpty() ? "done" : "skipped",
                System.currentTimeMillis(),
                message,
                reason,
                key);
            return true;
          });
    } catch (RuntimeException failure) {
      db.write(
          () -> {
            var rows =
                db.sql.queryForList(
                    "select attempts from logistics_outbox where event_key=? and"
                        + " delivery_state='pending'",
                    Integer.class,
                    key);
            if (!rows.isEmpty()) {
              int attempt = rows.getFirst() + 1;
              db.sql.update(
                  "update logistics_outbox set attempts=?,due_ms=?,delivery_state=?,reason=? where"
                      + " event_key=?",
                  attempt,
                  System.currentTimeMillis() + attempt * 1000L,
                  attempt >= 3 ? "dead" : "pending",
                  failure.getClass().getSimpleName(),
                  key);
            }
            return null;
          });
      return false;
    }
  }

  @GetMapping("/api/admin/v1/ops/logistics-events")
  Doc events(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    int limit = Math.clamp(size, 1, 100);
    var rows =
        db.sql.queryForList(
            "select"
                + " event_key,buyer_id,order_no,delivery_state,attempts,created_ms,finished_ms,message_id,reason"
                + " from logistics_outbox order by created_ms desc,event_key limit ? offset ?",
            limit,
            (long) Math.max(0, page - 1) * limit);
    return d(
        "items",
        rows,
        "total",
        db.sql.queryForObject("select count(*) from logistics_outbox", Long.class));
  }

  @PostMapping("/api/admin/v1/ops/logistics-events/{key}/replay")
  Doc replay(
      @RequestAttribute String owner,
      @PathVariable String key,
      @RequestHeader("Idempotency-Key") String requestKey) {
    return db.once(
        owner,
        "logistics-replay/" + key,
        requestKey,
        d(),
        () -> {
          var rows =
              db.sql.queryForList(
                  "select delivery_state from logistics_outbox where event_key=?",
                  String.class,
                  key);
          if (rows.isEmpty()) throw Fault.missing();
          // 已通知和已明确跳过的事件保持终态，只有故障死信重新投递。
          if (rows.getFirst().equals("dead"))
            db.sql.update(
                "update logistics_outbox set delivery_state='pending',attempts=0,due_ms=?,reason=''"
                    + " where event_key=?",
                System.currentTimeMillis(),
                key);
          return d("event_key", key, "previous_state", rows.getFirst());
        });
  }
}
