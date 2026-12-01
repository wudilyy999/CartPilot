package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import com.zaxxer.hikari.HikariDataSource;
import java.nio.file.Path;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.core.io.ClassPathResource;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.datasource.DataSourceTransactionManager;
import org.springframework.jdbc.datasource.init.ResourceDatabasePopulator;
import org.springframework.transaction.support.TransactionTemplate;

class DeadlineRestartTest {
  @TempDir Path directory;
  private static final Instant DUE = Instant.parse("2026-11-25T08:00:00Z");

  private HikariDataSource open() {
    var source = new HikariDataSource();
    source.setJdbcUrl(
        "jdbc:h2:file:"
            + directory.resolve("commerce").toAbsolutePath()
            + ";DATABASE_TO_LOWER=TRUE");
    source.setMaximumPoolSize(3);
    new ResourceDatabasePopulator(new ClassPathResource("schema.sql")).execute(source);
    return source;
  }

  private static Store store(HikariDataSource source) throws Exception {
    return new Store(
        new JdbcTemplate(source),
        new TransactionTemplate(new DataSourceTransactionManager(source)),
        source);
  }

  @Test
  void interruptedAgentRunCanReplayItsTerminalEventAndChargesUnknownUsageOnce() throws Exception {
    String owner = "restart-buyer", cid = "restart-conversation", runId = "restart-run";
    Doc ticket;
    try (var source = open()) {
      var db = store(source);
      var routes = new ModelRoutes(db, "offline", "", "", "");
      ticket = routes.reserve(routes.policy("buyer_chat"), "offline", 48).record();
      db.put(
          "conversation",
          owner,
          cid,
          d(
              "id",
              cid,
              "active_run_id",
              runId,
              "messages",
              List.of(d("id", "user", "role", "user", "content", "查库存"))));
      db.put(
          "run",
          owner,
          runId,
          d(
              "id",
              runId,
              "conversation_id",
              cid,
              "role",
              "buyer",
              "status",
              "running",
              "started",
              System.currentTimeMillis(),
              "message_id",
              "assistant",
              "events",
              List.of(d("type", "run.started")),
              "model_calls",
              List.of(d("status", "running"))));
    }
    for (int restart = 1; restart <= 2; restart++) {
      try (var source = open()) {
        var db = store(source);
        var routes = new ModelRoutes(db, "offline", "", "", "");
        var assistants =
            new Assistants(db, null, null, null, null, null, null, routes, "offline", "", "");
        try {
          var run = db.one("run", owner, runId);
          assertEquals("interrupted", run.s("status"));
          assertEquals("outcome_unknown", run.rows("model_calls").getFirst().s("status"));
          var conversation = assistants.conversation(owner, cid);
          assertFalse(conversation.containsKey("active_run_id"));
          assertEquals(2, conversation.rows("messages").size());
          assertTrue(db.list("proposal", owner).isEmpty());
          var body = new java.io.ByteArrayOutputStream();
          assistants
              .events(owner, runId, 1, new org.springframework.mock.web.MockHttpServletResponse())
              .writeTo(body);
          var replay = body.toString(java.nio.charset.StandardCharsets.UTF_8);
          assertFalse(replay.contains("event: run.started"));
          assertEquals(1, replay.lines().filter("event: run.finished"::equals).count());
          assertTrue(replay.contains("interrupted"));
          routes.settle(ticket, null, "cancelled");
          var ledger = db.one("model-budget", "buyer_chat", ticket.s("day"));
          assertEquals(0, ledger.n("held"));
          assertEquals(ticket.n("reserved"), ledger.n("used"));
          assertEquals(ticket.n("reserved"), ledger.n("unknown"));
          assertTrue(db.list("model-hold", "platform").isEmpty());
          assertEquals(1, db.list("model-call", "buyer_chat").size());
          assertEquals(
              "interrupted", db.one("model-call", "buyer_chat", ticket.s("id")).s("outcome"));
        } finally {
          assistants.stop();
        }
      }
    }
  }

  @Test
  void readinessRequiresTheTransactionalDatabaseToBeInitialized() {
    var source =
        new org.springframework.jdbc.datasource.DriverManagerDataSource(
            "jdbc:h2:mem:probe;DB_CLOSE_DELAY=-1");
    var jdbc = new JdbcTemplate(source);
    var probe = new Availability(jdbc);
    assertEquals("UP", probe.live().s("status"));
    assertEquals(503, probe.ready().getStatusCode().value());
    jdbc.execute("create table write_guard(id int primary key)");
    assertEquals(503, probe.ready().getStatusCode().value());
    jdbc.update("insert into write_guard values(1)");
    assertEquals("READY", probe.ready().getBody().s("status"));
  }

  @Test
  void twoWorkersResumeLegacyAndDeferredTasksFromDiskWithoutRepeatingSideEffects()
      throws Exception {
    // 独立文件库模拟升级前的未付款交易及旧版已发货订单。关闭连接池再按相同路径重启。
    try (var source = open()) {
      Store db = store(source);
      db.sql.update("insert into inventory(sku,price,stock) values('sku',200,8)");
      db.put(
          "order",
          "buyer",
          "unpaid",
          d(
              "order_no",
              "unpaid",
              "status",
              "pending_payment",
              "lines",
              List.of(d("sku_id", "sku", "quantity", 2)),
              "timeline",
              List.of()));
      db.put(
          "trade",
          "buyer",
          "trade",
          d(
              "trade_no",
              "trade",
              "orders",
              List.of(d("order_no", "unpaid")),
              "status",
              "pending_payment",
              "pay_deadline",
              DUE.toString()));
      for (String no : List.of("shipped", "disputed"))
        db.put(
            "order",
            "buyer",
            no,
            d(
                "order_no",
                no,
                "status",
                "shipped",
                "shipped_at",
                DUE.minus(Duration.ofDays(10)).toString(),
                "aftersale",
                no.equals("disputed") ? "in_progress" : "none",
                "timeline",
                List.of()));
    }
    try (var source = open()) {
      Store db = store(source);
      var trade = new Trade(db, null, null);
      var office = new Backoffice(db, null, trade);
      var deadlines = new CommerceDeadlines(db, office);
      deadlines.migrate();
      assertEquals(
          3, db.sql.queryForObject("select count(*) from commerce_deadline", Integer.class));
      assertEquals(0, deadlines.runDue(DUE.minusNanos(1)));
      try (var pool = Executors.newFixedThreadPool(2)) {
        var gate = new CountDownLatch(1);
        Callable<Integer> compete =
            () -> {
              gate.await();
              return deadlines.runDue(DUE);
            };
        var a = pool.submit(compete);
        var b = pool.submit(compete);
        gate.countDown();
        assertEquals(2, a.get(10, TimeUnit.SECONDS) + b.get(10, TimeUnit.SECONDS));
      }
      assertEquals("closed", db.one("trade", "buyer", "trade").s("status"));
      assertEquals(
          10, db.sql.queryForObject("select stock from inventory where sku='sku'", Integer.class));
      assertEquals(1, db.one("order", "buyer", "shipped").rows("timeline").size());
      assertEquals("shipped", db.one("order", "buyer", "disputed").s("status"));
      assertThrows(Fault.class, () -> office.confirm("buyer", "disputed", id()));
      assertEquals(
          1, db.sql.queryForObject("select count(*) from commerce_deadline", Integer.class));
      var order = db.one("order", "buyer", "disputed");
      db.put("order", "buyer", "disputed", order.with("aftersale", "none"));
    }
    try (var source = open()) {
      Store db = store(source);
      var deadlines =
          new CommerceDeadlines(db, new Backoffice(db, null, new Trade(db, null, null)));
      assertEquals(0, deadlines.runDue(DUE.plusSeconds(1799)));
      assertEquals(1, deadlines.runDue(DUE.plusSeconds(1800)));
      assertEquals(0, deadlines.runDue(DUE.plusSeconds(1801)));
      assertEquals("completed", db.one("order", "buyer", "disputed").s("status"));
      assertEquals(
          0, db.sql.queryForObject("select count(*) from commerce_deadline", Integer.class));
      System.out.println(
          "deadline recovery: 3 database opens, 2 competing workers, 1 stock restoration, 1"
              + " deferred receipt");
    }
  }
}
