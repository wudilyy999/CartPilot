package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import java.util.function.Supplier;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.stereotype.Component;
import org.springframework.transaction.support.TransactionTemplate;

@Component
class Store {
  final JdbcTemplate sql;
  final TransactionTemplate tx;
  private final String writeRecord;

  Store(JdbcTemplate sql, TransactionTemplate tx, javax.sql.DataSource source)
      throws java.sql.SQLException {
    this.sql = sql;
    this.tx = tx;
    try (var connection = source.getConnection()) {
      writeRecord =
          switch (connection.getMetaData().getDatabaseProductName()) {
            case "MySQL" ->
                "insert into records(kind,owner,id,payload) values(?,?,?,?) on duplicate key update"
                    + " payload=values(payload)";
            case "H2" ->
                "merge into records(kind,owner,id,payload) key(kind,owner,id) values(?,?,?,?)";
            default -> throw new IllegalArgumentException("不支持的数据库类型");
          };
    }
  }

  // 本地单库模式：一个短事务内完成库存、订单、幂等回执；外部模型调用不持锁。
  <T> T write(Supplier<T> work) {
    return tx.execute(
        t -> {
          sql.queryForObject("select id from write_guard where id=1 for update", Integer.class);
          return work.get();
        });
  }

  Optional<Doc> find(String kind, String owner, String id) {
    return sql
        .query(
            "select payload from records where kind=? and owner=? and id=?",
            (r, i) -> parse(r.getString(1)),
            kind,
            owner,
            id)
        .stream()
        .findFirst();
  }

  Doc one(String kind, String owner, String id) {
    return find(kind, owner, id).orElseThrow(Fault::missing);
  }

  List<Doc> list(String kind, String owner) {
    return sql.query(
        "select payload from records where kind=? and owner=? order by id",
        (r, i) -> parse(r.getString(1)),
        kind,
        owner);
  }

  Doc put(String kind, String owner, String id, Doc data) {
    if (kind.equals("order")
        && !org.springframework.transaction.support.TransactionSynchronizationManager
            .isActualTransactionActive()) return write(() -> put(kind, owner, id, data));
    sql.update(writeRecord, kind, owner, id, json(data));
    if (kind.equals("order")) OrderProjection.enqueue(sql, owner, id);
    return data;
  }

  void del(String kind, String owner, String id) {
    sql.update("delete from records where kind=? and owner=? and id=?", kind, owner, id);
  }

  Doc once(String owner, String route, String key, Doc body, Supplier<Doc> work) {
    if (key == null || key.isBlank() || key.length() > 128) throw Fault.bad("Idempotency-Key");
    return write(
        () -> {
          var prev = find("receipt", owner, key);
          if (prev.isPresent()) {
            var p = prev.get();
            if (!p.s("route").equals(route) || !body.equals(p.obj("body")))
              throw Fault.conflict("请求键已用于其他操作");
            AdminAudit.committed(this, true);
            return p.obj("result");
          }
          var result = work.get();
          put("receipt", owner, key, d("route", route, "body", body, "result", result));
          AdminAudit.committed(this, false);
          return result;
        });
  }
}
