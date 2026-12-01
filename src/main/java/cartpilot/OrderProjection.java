package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ops")
class OrderProjection {
  static final String TOPIC = "order.changed", GROUP = "order-search";
  // 评价认领和订单索引共享投递表，通过投递号关联到持久化的评价事件。
  private static final String INDEX_EVENT =
      "not exists (select 1 from records r where r.kind='review-delivery' and r.owner='platform'"
          + " and r.id=order_outbox.event_id)";
  final Store db;

  OrderProjection(Store db) {
    this.db = db;
    restoreTimestampPrecision(db);
    db.write(
        () -> {
          var missing =
              db.sql.query(
                  "select r.owner,r.id from records r left join order_search s on s.order_no=r.id"
                      + " where r.kind='order' and s.order_no is null and not exists(select 1 from"
                      + " order_outbox where order_outbox.order_no=r.id and delivery_state in"
                      + " ('pending','dead','discarded') and "
                      + INDEX_EVENT
                      + ")",
                  (rs, n) -> Map.entry(rs.getString(1), rs.getString(2)));
          missing.forEach(row -> enqueue(db.sql, row.getKey(), row.getValue()));
          return null;
        });
  }

  static void restoreTimestampPrecision(Store db) {
    boolean exists =
        Boolean.TRUE.equals(
            db.sql.query(
                "select * from order_search where 1=0",
                rs -> {
                  var metadata = rs.getMetaData();
                  for (int column = 1; column <= metadata.getColumnCount(); column++)
                    if ("created_subms".equalsIgnoreCase(metadata.getColumnLabel(column)))
                      return true;
                  return false;
                }));
    if (!exists) db.sql.execute("alter table order_search add column created_subms int");
    // 早期索引的摘要保存原始下单时间。分批恢复，重启后从剩余空值继续。
    boolean more;
    do {
      more =
          db.write(
              () -> {
                var batch =
                    db.sql.query(
                        "select order_no,summary_json from order_search where created_subms is null"
                            + " order by order_no limit 256",
                        (rs, n) ->
                            new Object[] {
                              Instant.parse(parse(rs.getString(2)).s("created_at")).getNano()
                                  % 1_000_000,
                              rs.getString(1)
                            });
                if (!batch.isEmpty())
                  db.sql.batchUpdate(
                      "update order_search set created_subms=? where order_no=?", batch);
                return batch.size() == 256;
              });
    } while (more);
  }

  static String enqueue(JdbcTemplate sql, String buyer, String no) {
    String id = id();
    long ms = System.currentTimeMillis();
    sql.update(
        "insert into"
            + " order_outbox(event_id,buyer_id,order_no,delivery_state,attempts,created_ms,due_ms)"
            + " values(?,?,?,'pending',0,?,?)",
        id,
        buyer,
        no,
        ms,
        ms);
    return id;
  }

  @Scheduled(
      fixedDelayString = "${cartpilot.index.poll-ms:1000}",
      initialDelayString = "${cartpilot.index.poll-ms:1000}")
  void drain() {
    var due =
        db.sql.queryForList(
            "select event_id from order_outbox where delivery_state='pending' and due_ms<=? order"
                + " by due_ms,event_id limit 50",
            String.class,
            System.currentTimeMillis());
    if (due.isEmpty()) return;
    long start = System.nanoTime();
    boolean good = true;
    for (String id : due) if (!deliver(id)) good = false;
    db.put(
        "job-state",
        "platform",
        GROUP,
        d(
            "name",
            GROUP,
            "service",
            "CartPilot",
            "schedule",
            "到期事件轮询",
            "last_run_at",
            now(),
            "last_result",
            good ? "succeeded" : "failed",
            "duration_ms",
            (System.nanoTime() - start) / 1000000,
            "leader",
            "本机 Java 进程"));
  }

  private Doc pending(String id) {
    return db
        .sql
        .query(
            "select buyer_id,order_no,attempts,first_failure_ms from order_outbox where event_id=?"
                + " and delivery_state='pending' and due_ms<=?",
            (rs, n) ->
                d(
                    "buyer",
                    rs.getString(1),
                    "no",
                    rs.getString(2),
                    "attempts",
                    rs.getInt(3),
                    "first_failure_ms",
                    rs.getObject(4)),
            id,
            System.currentTimeMillis())
        .stream()
        .findFirst()
        .orElse(null);
  }

  boolean deliver(String id) {
    try {
      return db.write(
          () -> {
            var event = pending(id);
            if (event == null) return true;
            String buyer = event.s("buyer"), no = event.s("no");
            var order = db.one("order", buyer, no);
            var review = db.find("review-delivery", "platform", id);
            if (review.isPresent()) order = ReviewProjection.apply(db, buyer, order, review.get());
            String summary = json(AdminOrders.row(order)), shop = order.obj("shop").s("id");
            Instant timestamp = Instant.parse(order.s("created_at"));
            long created = timestamp.toEpochMilli();
            int remainder = timestamp.getNano() % 1_000_000;
            int changed =
                db.sql.update(
                    "update order_search set"
                        + " buyer_id=?,shop_id=?,created_ms=?,created_subms=?,summary_json=? where"
                        + " order_no=?",
                    buyer,
                    shop,
                    created,
                    remainder,
                    summary,
                    no);
            if (changed == 0
                && db.sql.queryForObject(
                        "select count(*) from order_search where order_no=?", Integer.class, no)
                    == 0)
              db.sql.update(
                  "insert into"
                      + " order_search(order_no,buyer_id,shop_id,created_ms,created_subms,summary_json)"
                      + " values(?,?,?,?,?,?)",
                  no,
                  buyer,
                  shop,
                  created,
                  remainder,
                  summary);
            db.sql.update(
                "update order_outbox set delivery_state='done',attempts=attempts+1,finished_ms=?"
                    + " where event_id=?",
                System.currentTimeMillis(),
                id);
            db.sql.update(
                "update order_outbox set delivery_state='resolved' where order_no=? and"
                    + " delivery_state='discarded' and "
                    + INDEX_EVENT,
                no);
            return true;
          });
    } catch (RuntimeException failed) {
      // 投影事务已经回滚，再单独记录失败。错误文本中不包含订单或查询参数。
      db.write(
          () -> {
            var event = pending(id);
            if (event == null) return null;
            int attempts = event.n("attempts") + 1;
            long ms = System.currentTimeMillis();
            if (attempts < 3)
              db.sql.update(
                  "update order_outbox set"
                      + " attempts=?,due_ms=?,first_failure_ms=coalesce(first_failure_ms,?) where"
                      + " event_id=?",
                  attempts,
                  ms + 1000L * attempts,
                  ms,
                  id);
            else {
              String letter = id();
              var review = db.find("review-delivery", "platform", id);
              String topic = review.isPresent() ? ReviewProjection.TOPIC : TOPIC;
              db.sql.update(
                  "update order_outbox set delivery_state='dead',attempts=?,letter_id=? where"
                      + " event_id=?",
                  attempts,
                  letter,
                  id);
              db.put(
                  "dead-letter",
                  "platform",
                  letter,
                  d(
                      "id",
                      letter,
                      "delivery_id",
                      id,
                      "topic",
                      topic,
                      "group",
                      GROUP,
                      "event_type",
                      topic,
                      "key",
                      event.s("no"),
                      "review_id",
                      review.map(r -> r.s("review_id")).orElse(""),
                      "witness",
                      review.map(r -> r.s("witness")).orElse(""),
                      "attempts",
                      attempts,
                      "last_error",
                      "订单投影失败（" + failed.getClass().getSimpleName() + "）",
                      "first_failed_at",
                      Instant.ofEpochMilli(
                              event.get("first_failure_ms") instanceof Number n
                                  ? n.longValue()
                                  : ms)
                          .toString(),
                      "status",
                      "open"));
            }
            return null;
          });
      return false;
    }
  }

  boolean ready() {
    return flag().get("enabled").equals(true)
        && db.sql.queryForObject(
                "select count(*) from order_outbox where delivery_state in"
                    + " ('pending','dead','discarded') and "
                    + INDEX_EVENT,
                Long.class)
            == 0;
  }

  Doc flag() {
    return db.find("ops-switch", "platform", "order_index")
        .orElse(
            d(
                "key",
                "order_index",
                "label",
                "订单检索索引",
                "description",
                "索引追平后使用索引查询，积压期间查询原订单",
                "enabled",
                true,
                "auto",
                false,
                "updated_by",
                "默认配置",
                "updated_at",
                null));
  }

  @GetMapping("/switches")
  Doc switches() {
    return items(List.of(flag()));
  }

  @PutMapping("/switches/order_index")
  Doc toggle(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    if (!(b.get("enabled") instanceof Boolean)) throw Fault.bad("enabled");
    return db.once(
        owner,
        "switch-order-index",
        key,
        b,
        () ->
            db.put(
                "ops-switch",
                "platform",
                "order_index",
                flag()
                    .with("enabled", b.get("enabled"), "updated_by", owner, "updated_at", now())));
  }

  long count(String state) {
    return db.sql.queryForObject(
        "select count(*) from order_outbox where delivery_state=?", Long.class, state);
  }

  @GetMapping("/mq/topics")
  Doc topics() {
    var topics = new LinkedHashMap<String, Doc>();
    for (String topic : List.of(TOPIC, ReviewProjection.TOPIC))
      topics.put(
          topic, d("topic", topic, "group", GROUP, "backlog", 0, "tps", 0.0, "dead_letters", 0));
    db.sql.query(
        "select case when r.id is null then 'order.changed' else 'review.submitted' end as"
            + " topic,e.delivery_state,count(*) from order_outbox e left join records r on"
            + " r.kind='review-delivery' and r.owner='platform' and r.id=e.event_id where"
            + " e.delivery_state in ('pending','dead') or (e.delivery_state='done' and"
            + " e.finished_ms>=?) group by case when r.id is null then 'order.changed' else"
            + " 'review.submitted' end,e.delivery_state",
        rs -> {
          var row = topics.get(rs.getString(1));
          long count = rs.getLong(3);
          switch (rs.getString(2)) {
            case "pending" -> row.put("backlog", count);
            case "dead" -> row.put("dead_letters", count);
            case "done" -> row.put("tps", count / 60.0);
          }
        },
        System.currentTimeMillis() - 60000);
    return items(topics.values());
  }

  @GetMapping("/outbox")
  Doc outbox() {
    Long first =
        db.sql.queryForObject(
            "select min(created_ms) from order_outbox where delivery_state='pending'", Long.class);
    return items(
        List.of(
            d(
                "service",
                "CartPilot",
                "pending",
                count("pending"),
                "oldest_s",
                first == null ? 0 : (System.currentTimeMillis() - first) / 1000)));
  }

  @GetMapping("/jobs")
  Doc jobs() {
    return items(
        List.of(
            db.find("job-state", "platform", GROUP)
                .orElse(
                    d(
                        "name",
                        GROUP,
                        "service",
                        "CartPilot",
                        "schedule",
                        "到期事件轮询",
                        "last_result",
                        "unobserved",
                        "last_run_at",
                        null,
                        "duration_ms",
                        0,
                        "leader",
                        "本机 Java 进程"))));
  }

  @GetMapping("/mq/dead-letters")
  Doc letters(
      @RequestParam(defaultValue = "open") String status,
      @RequestParam(defaultValue = "") String topic,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(name = "page_size", defaultValue = "20") int size) {
    return Backoffice.page(
        db.list("dead-letter", "platform").stream()
            .filter(
                l ->
                    (status.isBlank() || status.equals("all") || l.s("status").equals(status))
                        && (topic.isBlank() || topic.equals(l.s("topic"))))
            .sorted(Comparator.comparing((Doc l) -> l.s("first_failed_at")).reversed())
            .toList(),
        page,
        size);
  }

  @GetMapping("/mq/dead-letters/{id}")
  Doc letter(@PathVariable String id) {
    var item = db.one("dead-letter", "platform", id);
    return item.with("payload", json(d("order_no", item.s("key"), "event_type", item.s("topic"))));
  }

  @PostMapping("/mq/dead-letters/{id}/{action:replay|discard}")
  Doc handle(
      @RequestAttribute String owner,
      @PathVariable String id,
      @PathVariable String action,
      @RequestBody(required = false) Doc input,
      @RequestHeader("Idempotency-Key") String key) {
    var body = input == null ? d() : input;
    String reason = Shipping.text(body, "reason", 500);
    return db.once(
        owner,
        "dead-letter/" + id + "/" + action,
        key,
        body,
        () -> resolve(owner, id, action, reason));
  }

  Doc resolve(String owner, String id, String action, String reason) {
    var letter = db.one("dead-letter", "platform", id);
    if (!letter.s("status").equals("open")) throw Fault.conflict("死信已处理");
    boolean replay = action.equals("replay");
    int changed =
        db.sql.update(
            "update order_outbox set"
                + " delivery_state=?,attempts=0,first_failure_ms=null,due_ms=? where"
                + " event_id=? and letter_id=? and delivery_state='dead'",
            replay ? "pending" : "discarded",
            System.currentTimeMillis(),
            letter.s("delivery_id"),
            id);
    if (changed != 1) throw Fault.conflict("投递状态已变化");
    return db.put(
        "dead-letter",
        "platform",
        id,
        letter.with(
            "status",
            replay ? "replayed" : "discarded",
            "reason",
            reason,
            "handled_by",
            owner,
            "handled_at",
            now()));
  }
}
