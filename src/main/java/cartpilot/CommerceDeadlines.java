package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;

@Component
class CommerceDeadlines {
  private final Store db;
  private final Backoffice office;

  CommerceDeadlines(Store db, Backoffice office) {
    this.db = db;
    this.office = office;
    migrate();
  }

  static void add(Store db, String kind, String buyer, String ref, Instant due) {
    db.sql.update(
        "insert into commerce_deadline(task_kind,buyer_id,ref_no,due_ms) values(?,?,?,?)",
        kind,
        buyer,
        ref,
        due.toEpochMilli());
  }

  static void remove(Store db, String kind, String buyer, String ref) {
    db.sql.update(
        "delete from commerce_deadline where task_kind=? and buyer_id=? and ref_no=?",
        kind,
        buyer,
        ref);
  }

  // 早期 Java 数据只有订单 JSON。一次性导入尚未结清的业务，既有任务保留原截止时间。
  void migrate() {
    db.write(
        () -> {
          if (db.find("migration", "commerce", "deadlines-v1").isPresent()) return null;
          for (String source : List.of("trade", "order")) {
            String task = source.equals("trade") ? "pay" : "receipt";
            db.sql.query(
                "select owner,id,payload from records r where kind=? and not exists (select 1 from"
                    + " commerce_deadline d where d.task_kind=? and d.buyer_id=r.owner and"
                    + " d.ref_no=r.id)",
                rs -> {
                  String owner = rs.getString(1), ref = rs.getString(2);
                  var record = parse(rs.getString(3));
                  var due = deadline(task, record);
                  if (due != null) add(db, task, owner, ref, due);
                },
                source,
                task);
          }
          return db.put("migration", "commerce", "deadlines-v1", d("at", now()));
        });
  }

  private static Instant deadline(String kind, Doc record) {
    if (kind.equals("pay"))
      return record.s("status").equals("pending_payment")
          ? Instant.parse(record.s("pay_deadline"))
          : null;
    if (!record.s("status").equals("shipped")) return null;
    String due = record.s("auto_confirm_at");
    return due.isBlank()
        ? Instant.parse(record.s("shipped_at")).plus(Duration.ofDays(10))
        : Instant.parse(due);
  }

  @Scheduled(fixedDelay = 30000)
  void poll() {
    runDue(Instant.now());
  }

  int runDue(Instant at) {
    var tasks =
        db.sql.query(
            "select task_kind,buyer_id,ref_no from commerce_deadline where due_ms<=? order by"
                + " due_ms,task_kind,buyer_id,ref_no limit 100",
            (rs, i) -> d("kind", rs.getString(1), "buyer", rs.getString(2), "ref", rs.getString(3)),
            at.toEpochMilli());
    int completed = 0;
    for (var task : tasks) if (db.write(() -> process(task, at))) completed++;
    return completed;
  }

  private boolean process(Doc task, Instant at) {
    String kind = task.s("kind"), buyer = task.s("buyer"), ref = task.s("ref");
    var rows =
        db.sql.queryForList(
            "select due_ms from commerce_deadline where task_kind=? and buyer_id=? and ref_no=?",
            Long.class,
            kind,
            buyer,
            ref);
    if (rows.isEmpty() || rows.getFirst() > at.toEpochMilli()) return false;
    var record = db.find(kind.equals("pay") ? "trade" : "order", buyer, ref).orElseGet(Doc::new);
    Instant due = deadline(kind, record);
    if (due == null) {
      remove(db, kind, buyer, ref);
      return false;
    }
    if (due.isAfter(at) || record.s("aftersale").equals("in_progress")) {
      long next =
          due.isAfter(at) ? due.toEpochMilli() + 1 : at.plus(Duration.ofMinutes(30)).toEpochMilli();
      db.sql.update(
          "update commerce_deadline set due_ms=? where task_kind=? and buyer_id=? and ref_no=?",
          next,
          kind,
          buyer,
          ref);
      return false;
    }
    if (kind.equals("pay")) office.close(buyer, record);
    else office.finishReceipt(buyer, record);
    return true;
  }
}
