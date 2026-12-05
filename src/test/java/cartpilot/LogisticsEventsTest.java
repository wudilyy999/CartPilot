package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;
import static org.springframework.test.web.servlet.request.MockMvcRequestBuilders.*;
import static org.springframework.test.web.servlet.result.MockMvcResultMatchers.*;

import com.zaxxer.hikari.HikariDataSource;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import org.junit.jupiter.api.*;
import org.junit.jupiter.api.io.TempDir;
import org.springframework.core.io.ClassPathResource;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.datasource.DataSourceTransactionManager;
import org.springframework.jdbc.datasource.init.ResourceDatabasePopulator;
import org.springframework.test.web.servlet.setup.MockMvcBuilders;
import org.springframework.transaction.support.TransactionTemplate;

class LogisticsEventsTest {
  @TempDir Path directory;
  MigrationFixture f;

  @BeforeEach
  void open() throws Exception {
    f = new MigrationFixture(directory);
  }

  @AfterEach
  void close() {
    f.close();
  }

  @Test
  void verifiesRawBytesTimestampBoundsConfigurationAndPayload() throws Exception {
    var body = f.event("exception", f.occurred);
    byte[] bytes = json(body).getBytes(StandardCharsets.UTF_8);
    String time = Long.toString(Instant.now().getEpochSecond());
    String signed = LogisticsEvents.signature(MigrationFixture.SECRET, time, bytes);
    assertEquals(
        401,
        assertThrows(Fault.class, () -> f.events.receive(f.carrier, time, "0".repeat(128), bytes))
            .status);
    assertEquals(
        401,
        assertThrows(
                Fault.class,
                () ->
                    f.events.receive(
                        f.carrier,
                        time,
                        signed,
                        json(body.with("description", "篡改")).getBytes(StandardCharsets.UTF_8)))
            .status);
    for (long delta : List.of(-301L, 31L)) {
      String old = Long.toString(Instant.now().getEpochSecond() + delta);
      assertEquals(
          "CARRIER_SIGNATURE",
          assertThrows(
                  Fault.class,
                  () ->
                      f.events.receive(
                          f.carrier,
                          old,
                          LogisticsEvents.signature(MigrationFixture.SECRET, old, bytes),
                          bytes))
              .code);
    }
    assertEquals(
        503,
        assertThrows(
                Fault.class,
                () ->
                    new LogisticsEvents(f.db, f.office, "", 10)
                        .receive(f.carrier, time, signed, bytes))
            .status);
    assertEquals(
        422, assertThrows(Fault.class, () -> f.receive(body.with("occurred_at", "bad"))).status);
    assertEquals(
        422, assertThrows(Fault.class, () -> f.receive(body.with("status", "invented"))).status);
    assertEquals(
        422, assertThrows(Fault.class, () -> f.receive(body.with("description", ""))).status);
    assertEquals(
        422,
        assertThrows(
                Fault.class,
                () -> f.receive(body.with("occurred_at", f.occurred.minusSeconds(60).toString())))
            .status);
    assertEquals(
        422,
        assertThrows(
                Fault.class,
                () -> f.receive(body.with("occurred_at", Instant.now().plusSeconds(60).toString())))
            .status);
    assertEquals(
        409, assertThrows(Fault.class, () -> f.receive(body.with("waybill_no", "another"))).status);
    assertEquals(
        404, assertThrows(Fault.class, () -> f.receive(body.with("order_no", id()))).status);
    var mvc = MockMvcBuilders.standaloneSetup(f.events).setControllerAdvice(new Errors()).build();
    mvc.perform(
            post("/callbacks/logistics/" + f.carrier)
                .header("X-Carrier-Timestamp", time)
                .header("X-Carrier-Signature", signed)
                .contentType("application/json")
                .content(bytes))
        .andExpect(status().isOk());
    mvc.perform(post("/callbacks/logistics/" + f.carrier).content(new byte[8193]))
        .andExpect(status().isUnprocessableEntity());
    mvc.perform(post("/callbacks/logistics/" + f.carrier).content(bytes))
        .andExpect(status().isUnauthorized());
  }

  @Test
  void sameEventConcurrentAcceptanceAndConsumptionHaveOneAtomicSideEffect() throws Exception {
    var rule = f.follow();
    var body = f.event("exception", f.occurred);
    Doc accepted;
    try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
      var gate = new CountDownLatch(1);
      var jobs = new ArrayList<Future<Doc>>();
      for (int i = 0; i < 24; i++)
        jobs.add(
            pool.submit(
                () -> {
                  gate.await();
                  return f.receive(body);
                }));
      gate.countDown();
      accepted = jobs.getFirst().get(30, TimeUnit.SECONDS);
      for (var job : jobs) assertEquals(accepted, job.get(30, TimeUnit.SECONDS));
    }
    String key = accepted.s("event_key");
    assertEquals(
        409, assertThrows(Fault.class, () -> f.receive(body.with("description", "不同载荷"))).status);
    try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
      var jobs = new ArrayList<Future<Boolean>>();
      for (int i = 0; i < 16; i++) jobs.add(pool.submit(() -> f.events.deliver(key)));
      for (var job : jobs) assertTrue(job.get(30, TimeUnit.SECONDS));
    }
    assertEquals("done", f.state(key));
    assertEquals(1, f.db.list("message", f.owner).size());
    var result = f.db.one("reminder", f.owner, rule.s("id"));
    assertEquals(1, result.n("trigger_count"));
    assertEquals(1, result.rows("history").size());
    String mid = result.rows("history").getFirst().s("message_id");
    assertEquals(
        mid,
        f.db
            .one("conversation", f.owner, rule.s("conversation_id"))
            .rows("messages")
            .getFirst()
            .s("id"));
    assertEquals(
        1,
        f.db.sql.queryForObject(
            "select attempts from logistics_outbox where event_key=?", Integer.class, key));
    assertEquals(2, f.db.one("order", f.owner, f.order).obj("shipment").rows("events").size());
    assertEquals(accepted, f.receive(body));
    assertEquals("done", f.events.replay("ops", key, id()).s("previous_state"));
    f.events.deliver(key);
    assertEquals(1, f.db.list("message", f.owner).size());
  }

  @Test
  void followRequiresOwnershipAndExplicitConsentAndNeverRecreatesDeletedContext() {
    assertEquals(
        404,
        assertThrows(
                Fault.class, () -> f.events.follow("another", f.order, d("enabled", true), id()))
            .status);
    assertEquals(
        422,
        assertThrows(
                Fault.class, () -> f.events.follow(f.owner, f.order, d("enabled", false), id()))
            .status);
    var rule = f.follow();
    assertEquals(rule.s("id"), f.follow().s("id"));
    var key = f.receive(f.event("exception", f.occurred)).s("event_key");
    f.db.del("conversation", f.owner, rule.s("conversation_id"));
    assertTrue(f.events.deliver(key));
    assertEquals("conversation_deleted", f.reason(key));
    assertTrue(f.db.list("message", f.owner).isEmpty());
    assertTrue(f.db.list("conversation", f.owner).isEmpty());
  }

  @Test
  void noFollowAndPausedRulesDoNotSendAndResumingNeedsANewEvent() {
    var body = f.event("exception", f.occurred);
    String key = f.receive(body).s("event_key");
    f.events.deliver(key);
    assertEquals("no_follow", f.reason(key));
    var rule = f.follow();
    var reminders = new Reminders(f.db, null, f.office);
    reminders.toggle(f.owner, rule.s("id"), d("status", "paused"));
    String paused = f.receive(f.event("exception", f.occurred.plusSeconds(1))).s("event_key");
    f.events.deliver(paused);
    assertEquals("inactive", f.reason(paused));
    reminders.toggle(f.owner, rule.s("id"), d("status", "active"));
    f.events.replay("ops", key, id());
    f.events.replay("ops", paused, id());
    f.events.drain();
    assertTrue(f.db.list("message", f.owner).isEmpty());
    String fresh = f.receive(f.event("exception", f.occurred.plusSeconds(2))).s("event_key");
    f.events.deliver(fresh);
    assertEquals(1, f.db.list("message", f.owner).size());
    reminders.deliver();
    assertEquals("active", f.db.one("reminder", f.owner, rule.s("id")).s("status"));
  }

  @Test
  void outOfOrderNormalDeliveredAndConfirmedStatesAreRecheckedAtConsumption() {
    var rule = f.follow();
    String old = f.receive(f.event("exception", f.occurred)).s("event_key");
    String newer = f.receive(f.event("in_transit", f.occurred.plusSeconds(2))).s("event_key");
    f.events.deliver(old);
    f.events.deliver(newer);
    assertEquals("superseded", f.reason(old));
    assertEquals("normal", f.reason(newer));
    String delivered = f.receive(f.event("delivered", f.occurred.plusSeconds(3))).s("event_key");
    assertEquals("completed", f.db.one("reminder", f.owner, rule.s("id")).s("status"));
    f.events.deliver(delivered);
    assertEquals("terminal", f.reason(delivered));
    assertEquals(409, assertThrows(Fault.class, f::follow).status);
    String late = f.receive(f.event("exception", f.occurred.plusSeconds(1))).s("event_key");
    f.events.deliver(late);
    assertEquals("terminal", f.reason(late));
    assertTrue(f.db.list("message", f.owner).isEmpty());
    assertEquals("delivered", f.db.one("order", f.owner, f.order).obj("shipment").s("last_status"));
  }

  @Test
  void buyerConfirmationCompletesFollowBeforeAnAcceptedEventCanNotify() {
    var rule = f.follow();
    String key = f.receive(f.event("exception", f.occurred)).s("event_key");
    f.office.confirm(f.owner, f.order, id());
    f.events.deliver(key);
    assertEquals("terminal", f.reason(key));
    assertEquals("completed", f.db.one("reminder", f.owner, rule.s("id")).s("status"));
    assertTrue(f.db.list("message", f.owner).isEmpty());
  }

  @Test
  void dailyBudgetIsEnforcedAndTheEventHasATerminalSkipReason() {
    f.follow();
    String day = LocalDate.now(ZoneId.of("Asia/Shanghai")).toString();
    f.db.put("logistics-count", f.owner, day, d("used", 20));
    String key = f.receive(f.event("exception", f.occurred)).s("event_key");
    f.events.deliver(key);
    assertEquals("daily_limit", f.reason(key));
    assertEquals(20, f.db.one("logistics-count", f.owner, day).n("used"));
    assertTrue(f.db.list("message", f.owner).isEmpty());
  }

  @Test
  void failedNotificationRollsBackAndDeadLettersReplayAfterRecoveryOnlyOnce() {
    var rule = f.follow();
    var body = f.event("exception", f.occurred);
    String key = f.receive(body).s("event_key");
    var broken =
        new Backoffice(f.db, null, f.trade) {
          @Override
          Doc notify(String owner, String type, String title, String body, String link) {
            super.notify(owner, type, title, body, link);
            throw new IllegalStateException("synthetic delivery failure");
          }
        };
    var worker = new LogisticsEvents(f.db, broken, MigrationFixture.SECRET, 10);
    for (int i = 0; i < 3; i++) {
      f.db.sql.update("update logistics_outbox set due_ms=0 where event_key=?", key);
      assertFalse(worker.deliver(key));
      assertTrue(f.db.list("message", f.owner).isEmpty());
      assertEquals(0, f.db.one("reminder", f.owner, rule.s("id")).n("trigger_count"));
      assertTrue(
          f.db.one("conversation", f.owner, rule.s("conversation_id")).rows("messages").isEmpty());
    }
    assertEquals("dead", f.state(key));
    String requestKey = id();
    assertEquals("dead", f.events.replay("ops", key, requestKey).s("previous_state"));
    assertTrue(f.events.deliver(key));
    assertEquals("done", f.state(key));
    f.events.replay("ops", key, requestKey);
    f.events.deliver(key);
    assertEquals(1, f.db.list("message", f.owner).size());
  }

  @Test
  void durablePendingEventsResumeAfterDatabaseReopenWithoutDuplicatingMessages() throws Exception {
    var rule = f.follow();
    var body = f.event("exception", f.occurred);
    String key = f.receive(body).s("event_key");
    for (int restart = 0; restart < 2; restart++) {
      f.close();
      f.open();
      assertEquals(key, f.receive(body).s("event_key"));
      f.events.deliver(key);
      assertEquals("done", f.state(key));
      assertEquals(1, f.db.list("message", f.owner).size());
      assertEquals(1, f.db.one("reminder", f.owner, rule.s("id")).n("trigger_count"));
    }
  }

  @Test
  void carrierAndEventIdentifiersCannotCollideAcrossCarriers() {
    String firstCarrier = "A_B", secondCarrier = "A";
    var order = f.db.one("order", f.owner, f.order);
    f.db.put(
        "order",
        f.owner,
        f.order,
        order.with("shipment", order.obj("shipment").with("carrier", firstCarrier)));
    var first = f.receive(firstCarrier, f.event("exception", f.occurred).with("event_id", "C"));
    f.db.put(
        "order",
        f.owner,
        f.order,
        order.with("shipment", order.obj("shipment").with("carrier", secondCarrier)));
    var second = f.receive(secondCarrier, f.event("exception", f.occurred).with("event_id", "B_C"));
    assertNotEquals(first.s("event_key"), second.s("event_key"));
  }
}

/** 文件库重开与真实 MySQL 共用同一业务夹具，每条测试使用独立合成身份和业务号。 */
class MigrationFixture implements AutoCloseable {
  static final String SECRET = "local-carrier-test-secret";
  final String owner = "migration-" + id(), order = id(), carrier = "LOCAL", waybill = id();
  final Instant occurred = Instant.now().minusSeconds(10);
  final Path directory;
  HikariDataSource source;
  Store db;
  Trade trade;
  Backoffice office;
  LogisticsEvents events;

  MigrationFixture(Path directory) throws Exception {
    this.directory = directory;
    open();
    db.put(
        "order",
        owner,
        order,
        d(
            "order_no",
            order,
            "trade_no",
            id(),
            "status",
            "shipped",
            "aftersale",
            "none",
            "shipped_at",
            occurred.minusSeconds(10).toString(),
            "shipment",
            d("carrier", carrier, "waybill_no", waybill, "events", List.of(d("status", "已发货"))),
            "lines",
            List.of(d("sku_id", "test-sku", "image", "/test.webp", "quantity", 1)),
            "timeline",
            List.of()));
  }

  void open() throws Exception {
    String mysql = System.getenv("CARTPILOT_MIGRATION_MYSQL_URL");
    if (mysql != null
        && !mysql.matches(
            "jdbc:mysql://(127\\.0\\.0\\.1|localhost):[0-9]+/cartpilot_acceptance_[a-z0-9_]+"))
      throw new IllegalArgumentException("仅允许本机验收库");
    source = new HikariDataSource();
    source.setJdbcUrl(
        mysql == null
            ? "jdbc:h2:file:"
                + directory.resolve("migration")
                + ";DATABASE_TO_LOWER=TRUE;LOCK_TIMEOUT=60000"
            : mysql);
    source.setUsername(mysql == null ? "sa" : "cartpilot_test");
    source.setPassword(
        mysql == null
            ? ""
            : Objects.requireNonNull(System.getenv("CARTPILOT_TEST_MYSQL_PASSWORD")));
    source.setMaximumPoolSize(4);
    source.setTransactionIsolation("TRANSACTION_READ_COMMITTED");
    new ResourceDatabasePopulator(
            new ClassPathResource(mysql == null ? "schema.sql" : "schema-mysql.sql"))
        .execute(source);
    db =
        new Store(
            new JdbcTemplate(source),
            new TransactionTemplate(new DataSourceTransactionManager(source)),
            source);
    trade = new Trade(db, null, null);
    office = new Backoffice(db, null, trade);
    events = new LogisticsEvents(db, office, SECRET, 10);
  }

  Doc event(String status, Instant time) {
    return d(
        "event_id",
        "e-" + id(),
        "order_no",
        order,
        "waybill_no",
        waybill,
        "status",
        status,
        "description",
        "合成物流事实",
        "occurred_at",
        time.toString());
  }

  Doc receive(Doc body) {
    return receive(carrier, body);
  }

  Doc receive(String carrier, Doc body) {
    String time = Long.toString(Instant.now().getEpochSecond());
    byte[] bytes = json(body).getBytes(StandardCharsets.UTF_8);
    return events.receive(carrier, time, LogisticsEvents.signature(SECRET, time, bytes), bytes);
  }

  Doc follow() {
    return events.follow(owner, order, d("enabled", true), id());
  }

  String state(String key) {
    return db.sql.queryForObject(
        "select delivery_state from logistics_outbox where event_key=?", String.class, key);
  }

  String reason(String key) {
    return db.sql.queryForObject(
        "select reason from logistics_outbox where event_key=?", String.class, key);
  }

  public void close() {
    if (source != null) source.close();
  }
}
