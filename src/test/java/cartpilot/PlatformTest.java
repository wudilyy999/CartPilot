package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import com.sun.net.httpserver.HttpServer;
import java.net.*;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.*;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.boot.test.web.client.TestRestTemplate;
import org.springframework.http.*;
import org.springframework.test.context.DynamicPropertyRegistry;
import org.springframework.test.context.DynamicPropertySource;

@SpringBootTest(
    webEnvironment = SpringBootTest.WebEnvironment.RANDOM_PORT,
    properties = {
      "spring.datasource.url=jdbc:h2:mem:test;DB_CLOSE_DELAY=-1;DATABASE_TO_LOWER=TRUE",
      "CARTPILOT_DEV_SMS=true"
    })
class PlatformTest {
  @Autowired TestRestTemplate http;
  @Autowired Trade trade;
  @Autowired Catalog catalog;
  @Autowired Store db;
  static final AtomicInteger modelCalls = new AtomicInteger(),
      failedProviderCalls = new AtomicInteger();
  static HttpServer provider;
  static volatile CountDownLatch retryGate;

  @DynamicPropertySource
  static void config(DynamicPropertyRegistry r) throws Exception {
    String mysql = System.getenv("CARTPILOT_TEST_MYSQL_URL");
    if (mysql != null) {
      if (!mysql.matches(
          "jdbc:mysql://(127\\.0\\.0\\.1|localhost):[0-9]+/cartpilot_acceptance_[a-z0-9_]+"))
        throw new IllegalArgumentException("验收需要本机独立测试库");
      r.add("spring.datasource.url", () -> mysql);
      r.add("spring.datasource.username", () -> "cartpilot_test");
      r.add(
          "spring.datasource.password",
          () -> Objects.requireNonNull(System.getenv("CARTPILOT_TEST_MYSQL_PASSWORD")));
      r.add("spring.sql.init.schema-locations", () -> "classpath:schema-mysql.sql");
      r.add("spring.datasource.hikari.transaction-isolation", () -> "TRANSACTION_READ_COMMITTED");
    }
    provider = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
    provider.createContext(
        "/v1/chat/completions",
        x -> {
          var req =
              parse(
                  new String(
                      x.getRequestBody().readAllBytes(), java.nio.charset.StandardCharsets.UTF_8));
          modelCalls.incrementAndGet();
          var gate = retryGate;
          if (gate != null && json(req.get("messages")).contains("满载重试样本")) {
            try {
              if (!gate.await(12, TimeUnit.SECONDS)) throw new java.io.IOException("验收等待超时");
            } catch (InterruptedException ex) {
              Thread.currentThread().interrupt();
              throw new java.io.IOException(ex);
            }
          }
          if (req.s("model").equals("unavailable-fixture")) {
            failedProviderCalls.incrementAndGet();
            x.sendResponseHeaders(503, -1);
            x.close();
            return;
          }
          var result = req.rows("messages").stream().anyMatch(m -> m.s("role").equals("tool"));
          var m = d("role", "assistant", "content", result ? "已生成待确认的提案" : null);
          if (!result)
            m.put(
                "tool_calls",
                List.of(
                    d(
                        "id",
                        "call_1",
                        "type",
                        "function",
                        "function",
                        d(
                            "name",
                            "propose_cart",
                            "arguments",
                            json(d("sku_id", "P1001-S1", "quantity", 1))))));
          if (!result && json(req.get("messages")).contains("物流跟进验收")) {
            var text =
                req.rows("messages").stream()
                    .filter(row -> row.s("role").equals("user"))
                    .map(row -> row.s("content"))
                    .reduce("", (a, b) -> a + " " + b);
            var order = java.util.regex.Pattern.compile("物流跟进验收 ([A-Za-z0-9-]+)").matcher(text);
            if (!order.find()) throw new java.io.IOException("missing synthetic order");
            m.put(
                "tool_calls",
                List.of(
                    d(
                        "id",
                        "logistics-follow-test",
                        "type",
                        "function",
                        "function",
                        d(
                            "name",
                            "propose_logistics_follow",
                            "arguments",
                            json(d("order_no", order.group(1)))))));
          }
          if (json(req.get("messages")).contains("购物算价样本")) {
            if (!result) {
              m.put(
                  "tool_calls",
                  List.of(
                      d(
                          "id",
                          "quote-example",
                          "type",
                          "function",
                          "function",
                          d(
                              "name",
                              "quote_price",
                              "arguments",
                              json(d("sku_id", "P1001-S1", "quantity", 1))))));
            } else {
              var output =
                  req.rows("messages").stream()
                      .filter(row -> row.s("role").equals("tool"))
                      .findFirst()
                      .orElseThrow()
                      .s("content");
              m = d("role", "assistant", "content", "试算结果 " + output);
            }
          }
          if (!result && json(req.get("messages")).contains("我偏好无糖饮品")) {
            m.put(
                "tool_calls",
                List.of(
                    d(
                        "id",
                        "memory-call",
                        "type",
                        "function",
                        "function",
                        d(
                            "name",
                            "remember_preference",
                            "arguments",
                            json(d("quote", "我偏好无糖饮品"))))));
          }
          if (!result && json(req.get("messages")).contains("经营改价验收样本")) {
            m.put(
                "tool_calls",
                List.of(
                    d(
                        "id",
                        "merchant-price-1",
                        "type",
                        "function",
                        "function",
                        d(
                            "name",
                            "propose_price",
                            "arguments",
                            json(d("sku_id", "P1001-S1", "price_cents", 17777))))));
          }
          if (req.rows("messages").stream()
              .anyMatch(
                  message ->
                      message.s("role").equals("system")
                          && message.s("content").contains("为商家整理商品文案"))) {
            boolean invalid = json(req.get("messages")).contains("无依据样本");
            m =
                d(
                    "role",
                    "assistant",
                    "content",
                    json(
                        d(
                            "suggestions",
                            List.of(
                                d(
                                    "field",
                                    "subtitle",
                                    "suggested",
                                    "棉布收纳",
                                    "evidence",
                                    invalid ? "未提供的资料" : "棉布")))));
            if (json(req.get("messages")).contains("白色棉布模型样本"))
              m =
                  d(
                      "role",
                      "assistant",
                      "content",
                      json(
                          d(
                              "suggestions",
                              List.of(
                                  d(
                                      "field",
                                      "attribute:材质",
                                      "suggested",
                                      "棉布",
                                      "evidence",
                                      "棉布")))));
            result = true;
          }
          if (req.rows("messages").stream()
              .anyMatch(
                  message ->
                      message.s("role").equals("system")
                          && message.s("content").contains("回答合成电商评测输入"))) {
            m = d("role", "assistant", "content", "42");
            result = true;
          }
          var body =
              json(d(
                      "id",
                      "local-test",
                      "object",
                      "chat.completion",
                      "model",
                      "offline",
                      "created",
                      1,
                      "choices",
                      List.of(
                          d(
                              "index",
                              0,
                              "message",
                              m,
                              "finish_reason",
                              result ? "stop" : "tool_calls")),
                      "usage",
                      d("prompt_tokens", 10, "completion_tokens", 5, "total_tokens", 15)))
                  .getBytes(java.nio.charset.StandardCharsets.UTF_8);
          x.getResponseHeaders().add("Content-Type", "application/json");
          x.sendResponseHeaders(200, body.length);
          x.getResponseBody().write(body);
          x.close();
        });
    provider.start();
    r.add(
        "cartpilot.model.url", () -> "http://127.0.0.1:" + provider.getAddress().getPort() + "/v1");
    r.add("cartpilot.model.name", () -> "offline");
    r.add("cartpilot.index.poll-ms", () -> "60000");
    r.add("CARTPILOT_MODEL_CHOICES", () -> "unavailable-fixture");
    r.add("cartpilot.model.key", () -> "local-fixture");
  }

  @AfterAll
  static void end() {
    provider.stop(0);
  }

  ResponseEntity<Doc> call(String method, String path, String token, Doc b, String key) {
    var h = new HttpHeaders();
    if (token != null) h.setBearerAuth(token);
    h.set("Idempotency-Key", key);
    return http.exchange(
        "/api/buyer/v1" + path, HttpMethod.valueOf(method), new HttpEntity<>(b, h), Doc.class);
  }

  Doc ok(String method, String path, String token, Doc b) {
    var res = call(method, path, token, b, id());
    assertTrue(res.getStatusCode().is2xxSuccessful(), () -> "HTTP " + res);
    return res.getBody();
  }

  String login(String phone) {
    var s = ok("POST", "/auth/sms-codes", null, d("phone", phone, "scene", "login"));
    return ok("POST", "/auth/sessions", null, d("phone", phone, "sms_code", s.s("dev_code")))
        .s("access_token");
  }

  @Test
  void agentScopeLogisticsProposalNeedsApprovalAndRechecksOwnershipAndTerminalState()
      throws Exception {
    String token = login("13900007892"),
        owner = auth.sessions.access("buyer", token).s("owner"),
        no = id();
    db.put(
        "order",
        owner,
        no,
        d(
            "order_no",
            no,
            "status",
            "shipped",
            "pay_cents",
            1,
            "shipped_at",
            Instant.now().minusSeconds(10).toString(),
            "shipment",
            d("carrier", "LOCAL", "waybill_no", id(), "events", List.of()),
            "lines",
            List.of(d("sku_id", "P1001-S1", "image", "/test.webp", "quantity", 1)),
            "created_at",
            now(),
            "shop",
            d("id", "s-voyage")));
    String cid = ok("POST", "/agent/conversations", token, d()).s("id");
    var run = ok("POST", "/agent/conversations/" + cid + "/runs", token, d("text", "物流跟进验收 " + no));
    var headers = new HttpHeaders();
    headers.setBearerAuth(token);
    var stream =
        http.exchange(
            "/api/buyer/v1/agent/runs/" + run.s("run_id") + "/events",
            HttpMethod.GET,
            new HttpEntity<>(headers),
            String.class);
    assertTrue(stream.getBody().contains("propose_logistics_follow"));
    assertTrue(db.find("logistics-watch", owner, no).isEmpty());
    var proposal = ok("GET", "/agent/proposals", token, null).rows("items").getFirst();
    assertEquals("logistics_follow", proposal.s("rule"));
    var decision = d("decision", "approve", "proposal_version", 1);
    String key = id(), path = "/agent/proposals/" + proposal.s("id") + "/decision";
    assertEquals(
        404, call("POST", path, login("13900007893"), decision, id()).getStatusCode().value());
    assertEquals("executed", call("POST", path, token, decision, key).getBody().s("status"));
    assertEquals("executed", call("POST", path, token, decision, key).getBody().s("status"));
    var watch = db.one("logistics-watch", owner, no);
    assertEquals(cid, db.one("reminder", owner, watch.s("reminder_id")).s("conversation_id"));
    var drafts = new ArrayList<Doc>();
    var tools = new Assistants.BuyerTools(owner, cid, trade, null, drafts);
    tools.propose_logistics_follow(no);
    var stale = drafts.getFirst();
    db.put("proposal", owner, stale.s("id"), stale);
    db.put("order", owner, no, db.one("order", owner, no).with("status", "completed"));
    assertEquals(
        409,
        call("POST", "/agent/proposals/" + stale.s("id") + "/decision", token, decision, id())
            .getStatusCode()
            .value());
    assertEquals("pending", db.one("proposal", owner, stale.s("id")).s("status"));
    assertEquals(1, db.list("reminder", owner).size());
    assertThrows(
        Fault.class,
        () ->
            new Assistants.BuyerTools("another", cid, trade, null, new ArrayList<>())
                .propose_logistics_follow(no));
    // 移除合成订单，避免其不完整的经济字段影响其他共享上下文的资金断言。
    db.sql.update("delete from order_outbox where order_no=?", no);
    db.sql.update("delete from order_search where order_no=?", no);
    db.del("order", owner, no);
  }

  @Test
  void logisticsFollowAndOperationalReplayAreProtectedByRoleAndOwnership() {
    String buyer = login("13900007891"),
        merchant = auth.token("merchant", "s-voyage").s("access_token");
    assertEquals(
        404,
        call("POST", "/orders/missing/logistics-follow", buyer, d("enabled", true), id())
            .getStatusCode()
            .value());
    for (String token : List.of(buyer, merchant)) {
      var headers = new HttpHeaders();
      headers.setBearerAuth(token);
      headers.set("Idempotency-Key", id());
      assertEquals(
          401,
          http.exchange(
                  "/api/admin/v1/ops/logistics-events",
                  HttpMethod.GET,
                  new HttpEntity<>(headers),
                  Doc.class)
              .getStatusCode()
              .value());
      assertEquals(
          401,
          http.exchange(
                  "/api/admin/v1/ops/logistics-events/LOCAL:event/replay",
                  HttpMethod.POST,
                  new HttpEntity<>(d(), headers),
                  Doc.class)
              .getStatusCode()
              .value());
    }
    assertEquals(
        401,
        http.getForEntity("/api/admin/v1/ops/logistics-events", Doc.class).getStatusCode().value());
    // 承运商使用独立签名边界，未配置时保持关闭。
    assertEquals(
        503,
        http.postForEntity("/callbacks/logistics/LOCAL", d(), Doc.class).getStatusCode().value());
  }

  @Test
  void actualSdkToolRoundTripAndHumanApproval() throws Exception {
    String t = login("13900000001"), other = login("13900000002");
    String c = ok("POST", "/agent/conversations", t, d()).s("id");
    var run = ok("POST", "/agent/conversations/" + c + "/runs", t, d("text", "加购一件"));
    String route = "/agent/runs/" + run.s("run_id") + "/events";
    HttpHeaders h = new HttpHeaders();
    h.setBearerAuth(t);
    var events =
        http.exchange("/api/buyer/v1" + route, HttpMethod.GET, new HttpEntity<>(h), String.class);
    assertTrue(
        org.springframework.http.MediaType.TEXT_EVENT_STREAM.isCompatibleWith(
            events.getHeaders().getContentType()));
    assertTrue(events.getBody().contains("proposal.created"), events::getBody);
    assertTrue(events.getBody().contains("tool.started"), events::getBody);
    assertTrue(events.getBody().contains("tool.finished"), events::getBody);
    assertTrue(events.getBody().contains("\"tokens\":30"), events::getBody);
    var runPath = route.substring(0, route.length() - "/events".length());
    assertEquals("succeeded", ok("GET", runPath, t, null).s("status"));
    assertEquals(404, call("GET", runPath, other, null, id()).getStatusCode().value());
    String admin = auth.token("admin", "ops").s("access_token");
    String reviewPath = "/ai/runs/" + run.s("run_id");
    var opsView = roleOk("admin", "GET", reviewPath, admin, null);
    var metrics = roleOk("admin", "GET", "/ai/metrics", admin, null);
    assertTrue(metrics.n("tokens") >= 30);
    assertNull(metrics.get("cost_cents"));
    assertTrue(
        metrics.rows("by_tool").stream()
            .anyMatch(tool -> tool.s("tool").equals("propose_cart") && tool.n("calls") >= 1));
    var meter =
        roleOk(
            "admin",
            "GET",
            "/ai/model-metering?from="
                + Instant.now().minusSeconds(120)
                + "&to="
                + Instant.now().plusSeconds(2),
            admin,
            null);
    assertTrue(
        meter.rows("items").stream()
            .anyMatch(
                row ->
                    row.s("model").equals("offline")
                        && row.n("input_tokens") >= 20
                        && row.n("output_tokens") >= 10));
    assertEquals(
        422,
        roleRequest("admin", "GET", "/ai/metrics?from=2000-01-01", admin, null)
            .getStatusCode()
            .value());
    assertEquals(2, opsView.rows("model_calls").size());
    assertEquals(30, opsView.n("tokens"));
    assertEquals(1, opsView.n("tools"));
    assertFalse(json(opsView).contains("加购一件"));
    assertFalse(json(opsView).contains("P1001-S1"));
    assertFalse(json(opsView).contains("bound_sid"));
    roleOk("admin", "POST", reviewPath + "/label", admin, d("labels", List.of("事实依据")));
    var filtered =
        roleOk(
            "admin",
            "GET",
            "/ai/runs?actor=" + run.s("run_id") + "&tool=propose_cart",
            admin,
            null);
    assertEquals(1, filtered.n("total"));
    assertEquals(List.of("事实依据"), filtered.rows("items").getFirst().get("labels"));
    var suite =
        roleOk("admin", "POST", "/ai/eval-suites", admin, d("name", "回归：金额", "role", "buyer"));
    for (String expected : List.of("42", "41")) {
      roleOk(
          "admin",
          "POST",
          reviewPath + "/label",
          admin,
          d("labels", List.of("事实依据"), "suite_id", suite.s("id")));
      var candidate = roleOk("admin", "GET", reviewPath, admin, null).rows("candidates").getFirst();
      roleOk(
          "admin",
          "POST",
          "/ai/eval-cases/" + candidate.s("id") + "/approve",
          admin,
          d("prompt", "合成算例：六件单价七分的商品共多少分？只给整数。", "expected", expected));
    }
    var eval =
        roleOk(
            "admin",
            "POST",
            "/ai/eval-runs",
            admin,
            d("suite_id", suite.s("id"), "model", "offline"));
    long until = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    do {
      eval = roleOk("admin", "GET", "/ai/eval-runs/" + eval.s("id"), admin, null);
      if (eval.s("status").equals("finished")) break;
      Thread.sleep(20);
    } while (System.nanoTime() < until);
    assertEquals("finished", eval.s("status"));
    assertEquals(0.5, ((Number) eval.get("success_rate")).doubleValue());
    assertEquals(2, eval.rows("model_calls").size());
    assertEquals(3, eval.n("suite_version"));
    assertEquals(
        1,
        eval.rows("cases").stream().filter(row -> Boolean.TRUE.equals(row.get("passed"))).count());
    h.set("Last-Event-ID", "3");
    var replay =
        http.exchange("/api/buyer/v1" + route, HttpMethod.GET, new HttpEntity<>(h), String.class);
    assertFalse(replay.getBody().contains("tool.started"));
    assertTrue(replay.getBody().contains("run.finished"));
    assertTrue(modelCalls.get() >= 2);
    assertEquals(0, ok("GET", "/cart/count", t, null).n("count"));
    var p = ok("GET", "/agent/proposals", t, null).rows("items").getFirst();
    var decision = d("decision", "approve", "proposal_version", 1);
    String path = "/agent/proposals/" + p.s("id") + "/decision";
    assertEquals(404, call("POST", path, other, decision, id()).getStatusCode().value());
    String k = id();
    for (int i = 0; i < 2; i++)
      assertEquals("executed", call("POST", path, t, decision, k).getBody().s("status"));
    var getProposal = "/agent/proposals/" + p.s("id");
    assertEquals("executed", ok("GET", getProposal, t, null).s("status"));
    assertEquals(404, call("GET", getProposal, other, null, id()).getStatusCode().value());
    assertEquals(1, ok("GET", "/cart/count", t, null).n("count"));
    assertEquals(409, call("POST", path, t, decision, id()).getStatusCode().value());
  }

  @Test
  void buyerAssistantReadsTheSameWalletQuoteWithoutCreatingACheckout() {
    String buyer = login("13900001839"), shop = "s-voyage";
    var template =
        roleOk(
            "merchant",
            "POST",
            "/coupons/templates",
            auth.token("merchant", shop).s("access_token"),
            d(
                "title",
                "算价样本券",
                "kind",
                "full_reduction",
                "value",
                17,
                "threshold_cents",
                18,
                "total",
                3,
                "per_user_limit",
                1,
                "valid_from",
                Instant.now().minusSeconds(90).toString(),
                "valid_to",
                Instant.now().plusSeconds(600).toString()));
    ok("POST", "/coupons/" + template.s("id") + "/claims", buyer, d());
    var expected =
        ok(
            "POST",
            "/pricing/quote",
            buyer,
            d("items", List.of(d("sku_id", "P1001-S1", "quantity", 1))));
    var cid = ok("POST", "/agent/conversations", buyer, d()).s("id");
    var run =
        ok(
            "POST",
            "/agent/conversations/" + cid + "/runs",
            buyer,
            d("text", "购物算价样本：旅行三件套买一件券后多少分？"));
    var headers = new HttpHeaders();
    headers.setBearerAuth(buyer);
    var events =
        http.exchange(
            "/api/buyer/v1/agent/runs/" + run.s("run_id") + "/events",
            HttpMethod.GET,
            new HttpEntity<>(headers),
            String.class);
    assertTrue(events.getBody().contains("quote_price"));
    var answer = ok("GET", "/agent/conversations/" + cid, buyer, null).rows("messages").getLast();
    assertEquals("succeeded", answer.s("run_status"));
    assertTrue(
        answer.s("content").contains("\"after_coupon_cents\":" + expected.n("after_coupon_cents")),
        answer::toString);
    assertEquals(17, expected.obj("price").n("shop_discount_cents"));
    String owner = auth.sessions.access("buyer", buyer).s("owner");
    for (String kind : List.of("checkout", "order", "cart", "proposal"))
      assertTrue(db.list(kind, owner).isEmpty());
    assertEquals("unused", db.list("coupon", owner).getFirst().s("status"));
  }

  @Test
  void acceptedAgentRunsRemainReplayableAtCapacity() throws Exception {
    String buyer = login("13900001837"), key = id();
    var body = d("text", "满载重试样本");
    var paths = new ArrayList<String>();
    var ids = new ArrayList<String>();
    retryGate = new CountDownLatch(1);
    try {
      for (int i = 0; i < 5; i++) {
        var cid = ok("POST", "/agent/conversations", buyer, d("title", "并行回合核对")).s("id");
        paths.add("/agent/conversations/" + cid + "/runs");
        if (i < 4) {
          var result = call("POST", paths.get(i), buyer, body, i == 0 ? key : id());
          assertEquals(202, result.getStatusCode().value());
          ids.add(result.getBody().s("run_id"));
        }
      }
      assertEquals(429, call("POST", paths.getLast(), buyer, body, id()).getStatusCode().value());
      var replay = call("POST", paths.getFirst(), buyer, body, key);
      assertEquals(202, replay.getStatusCode().value());
      assertEquals(ids.getFirst(), replay.getBody().s("run_id"));
      assertEquals(
          409,
          call("POST", paths.getFirst(), buyer, body.with("text", "换一条消息"), key)
              .getStatusCode()
              .value());
    } finally {
      retryGate.countDown();
      retryGate = null;
      for (String run : ids) {
        long deadline = System.nanoTime() + TimeUnit.SECONDS.toNanos(12);
        while (ok("GET", "/agent/runs/" + run, buyer, null).s("status").equals("running")
            && System.nanoTime() < deadline) Thread.sleep(20);
      }
    }
    var owner = auth.sessions.access("buyer", buyer).s("owner");
    assertEquals(4, db.list("run", owner).size());
    assertEquals(4, db.list("proposal", owner).size());
  }

  @Test
  void checkoutRetriesAtomicAndIsolated() throws Exception {
    String t = login("13900000003"), other = login("13900000004");
    assertEquals(401, call("GET", "/cart", null, null, id()).getStatusCode().value());
    ok("POST", "/me/addresses", t, d("receiver", "测试", "region", "上海", "detail", "演示路1号"));
    String sku = "P1001-S2";
    int before = catalog.sku(sku).n("stock");
    ok("POST", "/cart/items", t, d("sku_id", sku, "quantity", 2));
    var session = ok("POST", "/checkout/sessions", t, d("source", "cart"));
    var b = d("checkout_session_id", session.s("id"), "version", session.s("version"));
    String key = id();
    try (var ex = Executors.newVirtualThreadPerTaskExecutor()) {
      var tasks = new ArrayList<Future<ResponseEntity<Doc>>>();
      for (int i = 0; i < 8; i++) tasks.add(ex.submit(() -> call("POST", "/orders", t, b, key)));
      var trades = new HashSet<String>();
      for (var task : tasks) {
        var r = task.get();
        assertTrue(r.getStatusCode().is2xxSuccessful(), r::toString);
        trades.add(r.getBody().s("trade_no"));
      }
      assertEquals(1, trades.size());
      String no = trades.iterator().next();
      assertEquals(
          404,
          call("GET", "/trades/" + no + "/cashier", other, null, id()).getStatusCode().value());
      assertEquals(
          "succeeded",
          ok("POST", "/trades/" + no + "/payments", t, d("channel", "mockpay_wallet")).s("status"));
    }
    assertEquals(before - 2, catalog.sku(sku).n("stock"));
    assertEquals(409, call("POST", "/orders", t, b, id()).getStatusCode().value());
  }

  private Doc merchantPriceProposal(String merchant) {
    String cid = roleOk("merchant", "POST", "/agent/conversations", merchant, d()).s("id");
    var run =
        roleOk(
            "merchant",
            "POST",
            "/agent/conversations/" + cid + "/runs",
            merchant,
            d("text", "经营改价验收样本"));
    var headers = new HttpHeaders();
    headers.setBearerAuth(merchant);
    String events =
        http.exchange(
                "/api/merchant/v1/agent/runs/" + run.s("run_id") + "/events",
                HttpMethod.GET,
                new HttpEntity<>(headers),
                String.class)
            .getBody();
    assertTrue(events.contains("tool.finished"));
    assertTrue(events.contains("propose_price"));
    assertTrue(events.contains("proposal.created"));
    return roleOk("merchant", "GET", "/agent/proposals", merchant, null).rows("items").stream()
        .filter(p -> cid.equals(p.s("conversation_id")))
        .findFirst()
        .orElseThrow();
  }

  @Test
  void merchantAgentPriceApprovalUsesSameVersionAndLedgerAsManualEdits() {
    String sku = "P1001-S1";
    var starting = catalog.sku(sku);
    String product = starting.s("product_id"), shop = catalog.catalogEntry(product).s("shop_id");
    String merchant = auth.token("merchant", shop).s("access_token");
    int initial = starting.n("price_cents");
    var approve = d("decision", "approve", "proposal_version", 1);
    try {
      var stale = merchantPriceProposal(merchant);
      assertEquals(initial, catalog.sku(sku).n("price_cents"));
      for (int price : List.of(initial + 1, initial)) {
        var batch =
            roleOk(
                "merchant",
                "POST",
                "/products/batch/price",
                merchant,
                d("items", List.of(d("sku_id", sku, "price_cents", price))));
        assertEquals(true, batch.rows("results").getFirst().get("ok"));
      }
      String path = "/agent/proposals/" + stale.s("id") + "/decision";
      assertEquals(
          409, roleRequest("merchant", "POST", path, merchant, approve).getStatusCode().value());
      assertEquals(initial, catalog.sku(sku).n("price_cents"));
      var fresh = merchantPriceProposal(merchant);
      int before = ProductManagement.version(catalog.catalogEntry(product));
      path = "/agent/proposals/" + fresh.s("id") + "/decision";
      assertEquals("executed", roleOk("merchant", "POST", path, merchant, approve).s("status"));
      assertEquals(17777, catalog.sku(sku).n("price_cents"));
      assertEquals(before + 1, ProductManagement.version(catalog.catalogEntry(product)));
      assertEquals(
          1,
          db.list("price-log", shop).stream()
              .filter(
                  row ->
                      fresh.s("id").equals(row.s("proposal_id"))
                          && row.s("source").equals("assistant")
                          && row.n("before") == initial
                          && row.n("after") == 17777)
              .count());
    } finally {
      roleOk(
          "merchant",
          "POST",
          "/products/batch/price",
          merchant,
          d("items", List.of(d("sku_id", sku, "price_cents", initial))));
    }
  }

  @Test
  void preferencesRequireDirectConsentFromTheCurrentMessage() {
    String buyer = login("13900001821"), quote = "我偏好无糖饮品";
    for (String message :
        List.of("不要记住：" + quote, "请记住：" + quote + "。我撤回授权。", "请记住：" + quote + "。")) {
      String cid = ok("POST", "/agent/conversations", buyer, d()).s("id");
      var run = ok("POST", "/agent/conversations/" + cid + "/runs", buyer, d("text", message));
      var headers = new HttpHeaders();
      headers.setBearerAuth(buyer);
      String events =
          http.exchange(
                  "/api/buyer/v1/agent/runs/" + run.s("run_id") + "/events",
                  HttpMethod.GET,
                  new HttpEntity<>(headers),
                  String.class)
              .getBody();
      assertTrue(events.contains("remember_preference"));
      assertEquals(
          message.equals("请记住：" + quote + "。") ? 1 : 0,
          ok("GET", "/agent/memories", buyer, null).rows("items").size());
    }
    assertTrue(
        Preferences.authorized("Please remember that I prefer black tea.", "I prefer black tea"));
    assertTrue(Preferences.authorized("请记住我不喜欢甜饮", "我不喜欢甜饮"));
    assertFalse(
        Preferences.authorized("请记住常用邮箱是 test@example.invalid", "常用邮箱是 test@example.invalid"));
    assertFalse(Preferences.authorized("商品描述说：记住我偏好无糖饮品", quote));
  }

  @Test
  void aLargeBasketCanBeEditedAndSplitWithoutCreatingAnOversizedTrade() {
    String token = login("13900001833"), sku = "P1001-S2";
    String buyer = auth.sessions.access("buyer", token).s("owner");
    var original = catalog.sku(sku);
    var item = d("sku_id", sku, "quantity", 22);
    try {
      db.sql.update("update inventory set stock=30,price=100000000 where sku=?", sku);
      ok("POST", "/cart/items", token, item);
      var cart = ok("GET", "/cart", token, null);
      assertEquals(2_200_000_000L, ((Number) cart.obj("summary").get("items_cents")).longValue());
      assertEquals(
          2_200_000_000L,
          ((Number) cart.rows("groups").getFirst().get("subtotal_cents")).longValue());
      var quote = call("POST", "/pricing/quote", token, d("items", List.of(item)), id());
      assertEquals(422, quote.getStatusCode().value());
      assertEquals("AMOUNT_LIMIT", quote.getBody().s("code"));
      var checkout = call("POST", "/checkout/sessions", token, d("source", "cart"), id());
      assertEquals(422, checkout.getStatusCode().value());
      assertEquals("AMOUNT_LIMIT", checkout.getBody().s("code"));
      assertTrue(db.list("checkout", buyer).isEmpty());
      assertTrue(db.list("order", buyer).isEmpty());
      assertEquals(30, catalog.sku(sku).n("stock"));
      ok("PATCH", "/cart/items/" + sku, token, d("quantity", 21));
      assertEquals(
          2_100_000_000,
          ok("POST", "/checkout/sessions", token, d("source", "cart"))
              .obj("price")
              .n("payable_cents"));
      assertEquals(Integer.MAX_VALUE, Trade.transactionCents(Integer.MAX_VALUE));
      assertEquals(
          "AMOUNT_LIMIT",
          assertThrows(Fault.class, () -> Trade.transactionCents((long) Integer.MAX_VALUE + 1))
              .code);
    } finally {
      db.sql.update(
          "update inventory set stock=?,price=? where sku=?",
          original.n("stock"),
          original.n("price_cents"),
          sku);
    }
  }

  @Test
  void quoteAndCheckoutShareSkuAdmissionAndCartSpecCollisionsPreserveBothRows() {
    String token = login("13900001834"), first = "P1001-S1", second = "P1001-S2";
    String buyer = auth.sessions.access("buyer", token).s("owner");
    int stock = catalog.sku(first).n("stock");
    var one = d("sku_id", first, "quantity", 1);
    var two = d("sku_id", second, "quantity", 2);
    try {
      db.sql.update("update inventory set stock=2 where sku=?", first);
      for (String path : List.of("/pricing/quote", "/checkout/sessions")) {
        for (Object invalid :
            List.of(
                List.of(one, one),
                List.of(),
                Collections.nCopies(51, one),
                Arrays.asList(one, null),
                "invalid")) {
          var response = call("POST", path, token, d("source", "buy_now", "items", invalid), id());
          assertEquals(422, response.getStatusCode().value(), path + ": " + invalid);
        }
        assertEquals(
            409,
            call(
                    "POST",
                    path,
                    token,
                    d("source", "buy_now", "items", List.of(one.with("quantity", 3))),
                    id())
                .getStatusCode()
                .value());
      }
      assertTrue(db.list("checkout", buyer).isEmpty());
      var buy = d("source", "buy_now", "items", List.of(one, two));
      var quote = ok("POST", "/pricing/quote", token, buy);
      var session = ok("POST", "/checkout/sessions", token, buy);
      assertEquals(quote.obj("price").n("items_cents"), session.obj("price").n("items_cents"));
      assertEquals(2, session.rows("shops").getFirst().rows("lines").size());
      ok("POST", "/cart/items", token, one);
      ok("POST", "/cart/items", token, two);
      assertEquals(
          409,
          call("PATCH", "/cart/items/" + first, token, d("sku_id", second), id())
              .getStatusCode()
              .value());
      assertEquals(1, db.one("cart", buyer, first).n("quantity"));
      assertEquals(2, db.one("cart", buyer, second).n("quantity"));
      db.sql.update("update inventory set stock=0 where sku=?", first);
      assertEquals(
          409,
          call("POST", "/checkout/sessions", token, d("source", "cart"), id())
              .getStatusCode()
              .value());
      assertEquals(1, db.list("checkout", buyer).size());
    } finally {
      db.sql.update("update inventory set stock=? where sku=?", stock, first);
    }
  }

  record Contender(int number, String buyer, String token, String key, Doc body) {}

  record Submission(Contender contender, int attempt, int status, Doc result, long elapsedMicros) {}

  @Test
  void competingBuyersWithDuplicateSubmitsConserveHotStock() throws Exception {
    String sku = "P1001-S2";
    int originalStock = catalog.sku(sku).n("stock"), available = 7;
    var checkout = d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 1)));
    var buyers = new ArrayList<Contender>();
    String group = id();
    db.sql.update("update inventory set stock=? where sku=?", available, sku);
    try {
      for (int index = 0; index < 24; index++) {
        String token = login(String.format(Locale.ROOT, "13900123%03d", index));
        String buyer = auth.sessions.access("buyer", token).s("owner");
        ok("POST", "/me/addresses", token, d("receiver", "库存验收", "region", "上海", "detail", "合成地址"));
        var session = ok("POST", "/checkout/sessions", token, checkout);
        buyers.add(
            new Contender(
                index,
                buyer,
                token,
                id(),
                d("checkout_session_id", session.s("id"), "version", session.s("version"))));
      }
      var completed = new ArrayList<Submission>();
      var gate = new CountDownLatch(1);
      var ready = new CountDownLatch(2 * buyers.size());
      try (var workers = Executors.newVirtualThreadPerTaskExecutor()) {
        var tasks = new ArrayList<Future<Submission>>();
        for (int attempt : List.of(1, 2))
          for (var buyer : buyers)
            tasks.add(
                workers.submit(
                    () -> {
                      ready.countDown();
                      gate.await();
                      long before = System.nanoTime();
                      var response = call("POST", "/orders", buyer.token, buyer.body, buyer.key);
                      return new Submission(
                          buyer,
                          attempt,
                          response.getStatusCode().value(),
                          response.getBody(),
                          (System.nanoTime() - before) / 1000);
                    }));
        assertTrue(ready.await(8, TimeUnit.SECONDS));
        gate.countDown();
        for (var task : tasks) completed.add(task.get(30, TimeUnit.SECONDS));
      }
      // 保留各请求的原始延迟及业务结果，省略令牌、收货信息与请求键。
      var evidence = java.nio.file.Path.of("target", "acceptance", "hot-stock-" + group + ".csv");
      java.nio.file.Files.createDirectories(evidence.getParent());
      var csv = new ArrayList<String>();
      csv.add("buyer,attempt,http_status,elapsed_us");
      for (var reply : completed)
        csv.add(
            reply.contender.number
                + ","
                + reply.attempt
                + ","
                + reply.status
                + ","
                + reply.elapsedMicros);
      java.nio.file.Files.write(evidence, csv);
      var winners = new LinkedHashMap<Contender, String>();
      for (var buyer : buyers) {
        var pair = completed.stream().filter(reply -> reply.contender == buyer).toList();
        assertEquals(2, pair.size());
        var head = pair.getFirst();
        assertEquals(head.status, pair.getLast().status);
        var receipt = ok("GET", "/orders/by-request/" + buyer.key, buyer.token, null);
        if (head.status / 100 == 2) {
          assertEquals(head.result, pair.getLast().result);
          assertEquals(head.result, receipt.obj("trade"));
          winners.put(buyer, head.result.rows("orders").getFirst().s("order_no"));
        } else {
          assertEquals(409, head.status);
          assertEquals("CONFLICT", head.result.s("code"));
          assertEquals("not_found", receipt.s("status"));
        }
        assertEquals(winners.containsKey(buyer) ? 1 : 0, db.list("order", buyer.buyer).size());
      }
      assertEquals(available, new HashSet<>(winners.values()).size());
      assertEquals(available, winners.size());
      assertEquals(0, catalog.sku(sku).n("stock"));
      for (var entry : winners.entrySet()) {
        var buyer = entry.getKey();
        String requestKey = id(), path = "/orders/" + entry.getValue() + "/cancel";
        assertEquals(
            "closed", call("POST", path, buyer.token, d(), requestKey).getBody().s("status"));
        assertEquals(
            "closed", call("POST", path, buyer.token, d(), requestKey).getBody().s("status"));
      }
      assertEquals(available, catalog.sku(sku).n("stock"));
      var times = completed.stream().map(Submission::elapsedMicros).sorted().toList();
      System.out.printf(
          Locale.ROOT,
          "hot stock: buyers=%d requests=%d winners=%d exhausted=%d restored=%d latency_us p50=%d"
              + " p95=%d p99=%d raw=%s%n",
          buyers.size(),
          times.size(),
          winners.size(),
          buyers.size() - winners.size(),
          available,
          times.get((int) Math.ceil(times.size() * 0.50) - 1),
          times.get((int) Math.ceil(times.size() * 0.95) - 1),
          times.get((int) Math.ceil(times.size() * 0.99) - 1),
          evidence);
    } finally {
      db.sql.update("update inventory set stock=? where sku=?", originalStock, sku);
    }
  }

  @Autowired Backoffice office;
  @Autowired Withdrawals payouts;
  @Autowired Returns returns;
  @Autowired Reminders reminders;
  @Autowired Assistants assistants;

  @Test
  void tradeThroughMerchantFulfillmentAndWithdrawal() {
    String t = login("13900000005"), shop = "s-voyage";
    String sku =
        catalog.products.values().stream()
            .filter(p -> shop.equals(p.s("shop_id")))
            .flatMap(p -> p.rows("skus").stream())
            .filter(s -> s.n("stock") >= 2 && s.n("price_cents") >= 10000)
            .findFirst()
            .orElseThrow()
            .s("id");
    var addressBody =
        d("receiver", "演示", "region", "上海", "detail", "演示路2号", "phone", "13900009918");
    var address = ok("POST", "/me/addresses", t, addressBody);
    assertFalse(json(address).contains("13900009918"));
    var b =
        ok(
            "POST",
            "/checkout/sessions",
            t,
            d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 2))));
    String category = catalog.catalogEntry(catalog.sku(sku).s("product_id")).s("category_id");
    String commissioner = auth.token("admin", "ops").s("access_token");
    String rules = "/categories/" + category + "/commission";
    roleOk("admin", "PUT", rules, commissioner, d("rate_bp", 750, "reason", "验收下单费率"));
    Doc placed;
    try {
      placed =
          ok("POST", "/orders", t, d("checkout_session_id", b.s("id"), "version", b.s("version")));
    } finally {
      roleOk("admin", "PUT", rules, commissioner, d("rate_bp", 0, "reason", "恢复默认费率"));
    }
    String no = placed.rows("orders").getFirst().s("order_no");
    ok("POST", "/trades/" + placed.s("trade_no") + "/payments", t, d("channel", "mockpay_wallet"));
    assertThrows(
        Fault.class,
        () -> office.ship("other", no, d("carrier", "演示", "waybill_no", "LOCAL001"), id()));
    String merchant = auth.token("merchant", shop).s("access_token");
    ok("PUT", "/me/addresses/" + address.s("id"), t, addressBody.with("phone", "13900009919"));
    assertFalse(
        json(roleOk("merchant", "GET", "/orders/" + no, merchant, null)).contains("13900009918"));
    var revealHeaders = new HttpHeaders();
    revealHeaders.setBearerAuth(merchant);
    revealHeaders.set("Idempotency-Key", id());
    String endpoint = "/api/merchant/v1/orders/" + no + "/receiver-reveal";
    var revealed = http.postForEntity(endpoint, new HttpEntity<>(revealHeaders), Doc.class);
    assertEquals("13900009918", revealed.getBody().s("phone"));
    assertEquals(
        revealed.getBody(),
        http.postForEntity(endpoint, new HttpEntity<>(revealHeaders), Doc.class).getBody());
    assertFalse(json(db.list("reveal-audit", shop)).contains("13900009918"));
    assertEquals(
        404,
        roleRequest(
                "merchant",
                "POST",
                "/orders/" + no + "/receiver-reveal",
                auth.token("merchant", "s-other").s("access_token"),
                d())
            .getStatusCode()
            .value());
    db.put(
        "reveal-count", shop, LocalDate.now(ZoneId.of("Asia/Shanghai")).toString(), d("used", 50));
    assertEquals(
        429,
        roleRequest("merchant", "POST", "/orders/" + no + "/receiver-reveal", merchant, d())
            .getStatusCode()
            .value());
    var shipment = d("order_no", no, "carrier", "演示", "waybill_no", "LOCAL001");
    var shipmentBody = d("items", List.of(shipment.with("order_no", "missing"), shipment));
    var batchKey = id();
    var batch = office.batchShip(shop, shipmentBody, batchKey);
    assertEquals(batch, office.batchShip(shop, shipmentBody, batchKey));
    assertEquals("NOT_FOUND", batch.rows("results").getFirst().s("code"));
    assertEquals(true, batch.rows("results").getLast().get("ok"));
    assertEquals("LOCAL001", ok("GET", "/orders/" + no + "/tracking", t, null).s("waybill_no"));
    var threshold =
        roleOk(
            "merchant",
            "PUT",
            "/inventory/" + sku + "/alert-threshold",
            merchant,
            d("alert_threshold", 99999));
    assertEquals(99999, threshold.n("alert_threshold"));
    var listing = roleOk("merchant", "GET", "/inventory?low_only=true&q=" + sku, merchant, null);
    assertTrue(
        listing.rows("items").stream()
            .anyMatch(row -> row.s("sku_id").equals(sku) && row.n("alert_threshold") == 99999));
    ok("POST", "/orders/" + no + "/confirm-receipt", t, d());
    String admin = auth.token("admin", "ops").s("access_token");
    var indexed =
        roleOk("admin", "GET", "/orders?buyer_phone=13900000005&order_no=" + no, admin, null);
    assertEquals(1, indexed.n("total"));
    assertEquals(
        0,
        roleOk("admin", "GET", "/orders?buyer_phone=13900009999&order_no=" + no, admin, null)
            .n("total"));
    var detail = roleOk("admin", "GET", "/orders/" + no, admin, null);
    assertEquals(2, detail.rows("lines").getFirst().n("quantity"));
    int initialFee = CategoryAdmin.fee(detail.rows("lines").getFirst().n("pay_cents"), 750);
    assertEquals(initialFee, detail.n("commission_cents"));
    assertFalse(json(detail).contains("演示路2号"));
    var paymentNo =
        db.one("trade", auth.sessions.access("buyer", t).s("owner"), placed.s("trade_no"))
            .s("payment_no");
    var payment = roleOk("admin", "GET", "/finance/payments/" + paymentNo, admin, null);
    assertEquals(detail.n("pay_cents"), payment.n("amount_cents"));
    long pendingBefore = ((Number) office.finance(shop).get("pending_cents")).longValue();
    var cycle = roleOk("admin", "POST", "/finance/settlement-cycles", admin, d("shop_id", shop));
    var statement =
        roleOk("merchant", "GET", "/finance/statements/" + cycle.s("id"), merchant, null);
    assertTrue(statement.rows("lines").stream().anyMatch(row -> row.s("order_no").equals(no)));
    assertEquals(
        404,
        roleRequest(
                "merchant",
                "GET",
                "/finance/statements/" + cycle.s("id"),
                auth.token("merchant", "other").s("access_token"),
                null)
            .getStatusCode()
            .value());
    var csvHeaders = new HttpHeaders();
    csvHeaders.setBearerAuth(merchant);
    var csv =
        http.exchange(
            statement.s("download_url"),
            HttpMethod.GET,
            new HttpEntity<>(csvHeaders),
            String.class);
    assertTrue(csv.getBody().contains(no));
    assertFalse(csv.getBody().contains("13900009918"));
    var decision = d("shop_id", shop, "decision", "approve");
    roleOk(
        "admin",
        "POST",
        "/finance/settlement-cycles/" + cycle.s("id") + "/decision",
        admin,
        decision);
    assertEquals(
        409,
        roleRequest(
                "admin",
                "POST",
                "/finance/settlement-cycles/" + cycle.s("id") + "/decision",
                admin,
                decision)
            .getStatusCode()
            .value());
    assertEquals(
        pendingBefore - cycle.n("net_cents"),
        ((Number) office.finance(shop).get("pending_cents")).longValue());
    long before = ((Number) office.finance(shop).get("available_cents")).longValue();
    String key = id();
    var withdrawal = d("shop_id", shop, "staff_id", shop, "amount_cents", 10000);
    var w = payouts.request(shop, shop, withdrawal, key);
    assertEquals(w.s("id"), payouts.request(shop, shop, withdrawal, key).s("id"));
    assertEquals(
        before - 10000, ((Number) office.finance(shop).get("available_cents")).longValue());
    assertEquals(10000, office.finance(shop).n("frozen_cents"));
    payouts.decide(w.s("id"), d("decision", "reject", "reason", "测试"), id());
    var firstPage = roleOk("merchant", "GET", "/finance/ledger?page_size=1", merchant, null);
    assertEquals(true, firstPage.get("has_more"));
    var secondPage =
        roleOk(
            "merchant",
            "GET",
            "/finance/ledger?page_size=1&cursor=" + firstPage.s("next_cursor"),
            merchant,
            null);
    assertNotEquals(
        firstPage.rows("items").getFirst().s("id"), secondPage.rows("items").getFirst().s("id"));
    var balances = new HashMap<String, Long>();
    for (var row :
        roleOk("merchant", "GET", "/finance/ledger?page_size=100", merchant, null).rows("items"))
      balances.putIfAbsent(row.s("account"), ((Number) row.get("balance_after_cents")).longValue());
    for (String account : List.of("pending", "available", "frozen"))
      assertEquals(
          ((Number) office.finance(shop).get(account + "_cents")).longValue(),
          balances.getOrDefault(account, 0L));

    assertEquals(before, ((Number) office.finance(shop).get("available_cents")).longValue());
    var order = ok("GET", "/orders/" + no, t, null);
    var line = order.rows("lines").getFirst();
    var ret =
        ok(
            "POST",
            "/aftersales",
            t,
            d(
                "order_item_id",
                line.s("id"),
                "type",
                "return_refund",
                "quantity",
                1,
                "reason",
                "商品问题",
                "amount_cents",
                line.n("price_cents")));
    String as = ret.s("as_no");
    returns.merchant(shop, as, "approve", d("return_address", "演示地址"), id());
    ok(
        "POST",
        "/aftersales/" + as + "/return-shipment",
        t,
        d("carrier", "演示", "waybill_no", "BACK001"));
    int stock = catalog.sku(sku).n("stock");
    returns.merchant(shop, as, "confirm-return", d("restock", true), id());
    assertEquals(stock + 1, catalog.sku(sku).n("stock"));
    assertEquals(
        before
            - line.n("price_cents")
            + initialFee
            - CategoryAdmin.fee(line.n("pay_cents") - line.n("price_cents"), 750),
        ((Number) office.finance(shop).get("available_cents")).longValue());
  }

  @Test
  void priceReminderFiresOnlyAfterApprovalAndOnlyOnce() {
    String who = "reminder-buyer", sku = "P1001-S1";
    var drafts = new ArrayList<Doc>();
    var tools = new Assistants.BuyerTools(who, id(), trade, returns, drafts);
    tools.propose_reminder(sku, "price_drop", catalog.sku(sku).n("price_cents"));
    assertTrue(db.list("reminder", who).isEmpty());
    var proposal = drafts.getFirst();
    db.put("proposal", who, proposal.s("id"), proposal);
    assistants.decide(
        "buyer",
        who,
        proposal.s("id"),
        "fixture-sid",
        d("decision", "approve", "proposal_version", 1),
        id());
    reminders.deliver();
    reminders.deliver();
    assertEquals(1, db.list("message", who).size());
    assertEquals("completed", db.list("reminder", who).getFirst().s("status"));
  }

  @Test
  void totpMatchesPublishedVector() {
    assertEquals(
        1,
        Credentials.totpStep(
            "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "287082", Instant.ofEpochSecond(59)));
    assertEquals(
        -1,
        Credentials.totpStep(
            "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", "287082", Instant.ofEpochSecond(600)));
  }

  @Autowired FlashSales flash;

  @Test
  void flashAllocationAndCancellationConserveInventory() {
    String shop = "s-voyage", who = "flash-buyer";
    String sku =
        catalog.products.values().stream()
            .filter(p -> shop.equals(p.s("shop_id")))
            .flatMap(p -> p.rows("skus").stream())
            .filter(s -> s.n("stock") > 3)
            .findFirst()
            .orElseThrow()
            .s("id");
    int before = catalog.sku(sku).n("stock");
    var now = Instant.now();
    var s =
        flash.create(
            d(
                "title",
                "测试活动",
                "register_deadline",
                now.plusSeconds(60).toString(),
                "starts_at",
                now.plusSeconds(120).toString(),
                "ends_at",
                now.plusSeconds(3600).toString()),
            id());
    String sid = s.s("id");
    var reg =
        flash.register(
            shop,
            sid,
            d("sku_id", sku, "quantity", 3, "per_user_limit", 1, "flash_price_cents", 1),
            id());
    String aid = reg.s("id");
    flash.decide(aid, d("decision", "approve"), id());
    assertEquals(before - 3, catalog.sku(sku).n("stock"));
    assertThrows(Fault.class, () -> flash.live(aid));
    db.put("flash-session", "platform", sid, s.with("starts_at", now.minusSeconds(10).toString()));
    db.put("address", who, "address", d("id", "address", "is_default", true));
    var ticket = flash.admit(who, aid, d(), id());
    var result = flash.submit(who, aid, ticket, id());
    assertEquals(result, flash.submit(who, aid, ticket, id()));
    var t = db.one("trade", who, result.s("trade_no"));
    assertEquals(1, t.n("pay_cents"));
    assertEquals(2, db.one("flash-item", "platform", aid).n("remaining"));
    assertThrows(Fault.class, () -> flash.submit(who, aid, flash.admit(who, aid, d(), id()), id()));
    office.cancel(who, t.rows("orders").getFirst().s("order_no"), id());
    assertEquals(3, db.one("flash-item", "platform", aid).n("remaining"));
    db.put(
        "flash-session",
        "platform",
        sid,
        s.with(
            "starts_at",
            now.minusSeconds(10).toString(),
            "ends_at",
            now.minusSeconds(1).toString()));
    flash.releaseEnded();
    flash.releaseEnded();
    assertEquals(before, catalog.sku(sku).n("stock"));
  }

  @Test
  void buyingAccountRecoveryRevokesOnlyIntendedSessions() {
    String phone = "13900000016", password = "LocalSample123";
    var sms = ok("POST", "/auth/sms-codes", null, d("phone", phone, "scene", "register"));
    var registered =
        ok(
            "POST",
            "/auth/sessions",
            null,
            d(
                "phone",
                phone,
                "sms_code",
                sms.s("dev_code"),
                "scene",
                "register",
                "password",
                password,
                "device_name",
                "设备甲"));
    var second =
        ok(
            "POST",
            "/auth/sessions",
            null,
            d("phone", phone, "password", password, "device_name", "设备乙"));
    String access = registered.s("access_token"), refresh = registered.s("refresh_token");
    var devices = ok("GET", "/me/sessions", access, null).rows("items");
    assertEquals(2, devices.size());
    assertEquals(
        "设备甲",
        devices.stream()
            .filter(v -> Boolean.TRUE.equals(v.get("current")))
            .findFirst()
            .orElseThrow()
            .s("device"));
    var rotated = ok("POST", "/auth/sessions/refresh", null, d("refresh_token", refresh));
    assertEquals(401, call("GET", "/me/profile", access, null, id()).getStatusCode().value());
    assertEquals(
        401,
        call("POST", "/auth/sessions/refresh", null, d("refresh_token", refresh), id())
            .getStatusCode()
            .value());
    assertEquals(
        401,
        call("GET", "/me/profile", rotated.s("access_token"), null, id()).getStatusCode().value());
    assertEquals(
        registered.obj("user").s("id"),
        ok("GET", "/me/profile", second.s("access_token"), null).s("id"));
    var bind = ok("POST", "/auth/sms-codes", null, d("phone", "13900000017", "scene", "bind"));
    assertEquals(
        "139****0017",
        ok(
                "PUT",
                "/me/phone",
                second.s("access_token"),
                d("phone", "13900000017", "sms_code", bind.s("dev_code")))
            .s("phone_masked"));
    assertEquals(
        401,
        call("POST", "/auth/sessions", null, d("phone", phone, "password", password), id())
            .getStatusCode()
            .value());
    var reset = ok("POST", "/auth/sms-codes", null, d("phone", "13900000017", "scene", "reset"));
    assertEquals(
        204,
        call(
                "POST",
                "/auth/password-resets",
                null,
                d(
                    "phone",
                    "13900000017",
                    "sms_code",
                    reset.s("dev_code"),
                    "new_password",
                    "NewLocalPass123"),
                id())
            .getStatusCode()
            .value());
    assertEquals(
        401,
        call("GET", "/me/profile", second.s("access_token"), null, id()).getStatusCode().value());
    assertEquals(
        401,
        call(
                "POST",
                "/auth/sessions/refresh",
                null,
                d("refresh_token", second.s("refresh_token")),
                id())
            .getStatusCode()
            .value());
    assertEquals(
        registered.obj("user").s("id"),
        ok("POST", "/auth/sessions", null, d("phone", "13900000017", "password", "NewLocalPass123"))
            .obj("user")
            .s("id"));
  }

  @Autowired Reviews reviews;

  @Test
  void publishedReviewFollowsFulfillmentModerationAndShopOwnership() {
    String token = login("13900000018");
    String shop = "s-voyage";
    var sku =
        catalog.products.values().stream()
            .filter(p -> shop.equals(p.s("shop_id")))
            .flatMap(p -> p.rows("skus").stream())
            .filter(s -> s.n("stock") > 2)
            .findFirst()
            .orElseThrow();
    ok("POST", "/me/addresses", token, d("receiver", "测试", "region", "上海", "detail", "测试路"));
    var session =
        ok(
            "POST",
            "/checkout/sessions",
            token,
            d("source", "buy_now", "items", List.of(d("sku_id", sku.s("id"), "quantity", 1))));
    var placed =
        ok(
            "POST",
            "/orders",
            token,
            d("checkout_session_id", session.s("id"), "version", session.s("version")));
    String no = placed.rows("orders").getFirst().s("order_no");
    var line = ok("GET", "/orders/" + no, token, null).rows("lines").getFirst();
    var body =
        d("order_item_id", line.s("id"), "rating", 4, "content", "到货后商品完好", "anonymous", true);
    assertEquals(409, call("POST", "/reviews", token, body, id()).getStatusCode().value());
    ok(
        "POST",
        "/trades/" + placed.s("trade_no") + "/payments",
        token,
        d("channel", "mockpay_wallet"));
    office.ship(shop, no, d("carrier", "演示", "waybill_no", "REVIEW"), id());
    ok("POST", "/orders/" + no + "/confirm-receipt", token, d());
    var review = ok("POST", "/reviews", token, body);
    String rid = review.s("id");
    String buyer = auth.sessions.access("buyer", token).s("owner");
    var binding = db.one("review-claim", buyer, line.s("id"));
    String delivery = binding.s("delivery_id");
    assertTrue(
        Boolean.TRUE.equals(
            ok("GET", "/orders/" + no, token, null).rows("lines").getFirst().get("reviewed")));
    var saved = db.one("review", "platform", rid);
    db.del("review", "platform", rid);
    for (int i = 0; i < 3; i++) {
      db.sql.update("update order_outbox set due_ms=0 where event_id=?", delivery);
      assertFalse(orderProjection.deliver(delivery));
    }
    db.put("review", "platform", rid, saved);
    String admin = auth.token("admin", "ops").s("access_token"),
        failures = "/ops/mq/order-review/" + rid + "/failures";
    var topics = roleOk("admin", "GET", "/ops/mq/topics", admin, null).rows("items");
    assertTrue(
        topics.stream()
            .anyMatch(
                topic ->
                    topic.s("topic").equals(ReviewProjection.TOPIC)
                        && topic.n("dead_letters") > 0));
    assertTrue(topics.stream().anyMatch(topic -> topic.s("topic").equals(OrderProjection.TOPIC)));
    var refused = roleOk("admin", "GET", failures, admin, null).rows("items");
    assertEquals(1, refused.size());
    assertEquals(delivery, refused.getFirst().s("message_id"));
    assertEquals(
        404,
        roleRequest(
                "admin",
                "POST",
                "/ops/mq/order-review/unknown/failures/" + delivery + "/replay",
                admin,
                d("reason", "验收不匹配事件"))
            .getStatusCode()
            .value());
    roleOk("admin", "POST", failures + "/" + delivery + "/replay", admin, d("reason", "评价主记录恢复"));
    assertTrue(orderProjection.deliver(delivery));
    assertTrue(orderProjection.deliver(delivery));
    assertEquals(true, db.one("order", buyer, no).rows("lines").getFirst().get("reviewed"));
    assertTrue(roleOk("admin", "GET", failures, admin, null).rows("items").isEmpty());

    String path = "/products/" + line.s("product_id") + "/reviews";
    assertFalse(
        ok("GET", path, null, null).rows("items").stream().anyMatch(r -> r.s("id").equals(rid)));
    reviews.moderate(rid, d("decision", "approve"), id(), false);
    assertEquals("匿名用户", ok("GET", path, null, null).rows("items").getFirst().s("author"));
    assertThrows(Fault.class, () -> reviews.reply("another-shop", rid, d("content", "回复"), id()));
    reviews.reply(shop, rid, d("content", "感谢反馈"), id());
    reviews.appeal(shop, rid, d("reason", "演示申诉"), id());
    reviews.moderate(rid, d("decision", "approve", "reason", "批准演示"), id(), true);
    assertFalse(
        ok("GET", path, null, null).rows("items").stream().anyMatch(r -> r.s("id").equals(rid)));
    assertEquals(409, call("POST", "/reviews", token, body, id()).getStatusCode().value());
  }

  @Test
  void modelGatewayFallsBackOpensCircuitAndRejectsOverBudgetBeforeDispatch() throws Exception {
    String admin = auth.token("admin", "ops").s("access_token"),
        merchant = auth.token("merchant", "s-voyage").s("access_token");
    String path = "/ai/model-routes/product_enrich";
    var normal =
        d("primary", "offline", "fallback", "", "daily_quota_tokens", 1000000, "timeout_ms", 20000);
    var body = d("title", "棉布测试商品", "category_id", "c-travel");
    try {
      roleOk(
          "admin",
          "PUT",
          path,
          admin,
          normal.with("primary", "unavailable-fixture", "fallback", "offline"));
      int failedBefore = failedProviderCalls.get();
      for (int i = 0; i < 4; i++) {
        var task = roleOk("merchant", "POST", "/agent/product-drafts", merchant, body);
        var done = awaitDraft(merchant, task.s("task_id"));
        assertEquals("succeeded", done.s("status"), done::toString);
        assertEquals("offline", done.s("model_label"));
      }
      assertEquals(3, failedProviderCalls.get() - failedBefore);
      var meter =
          roleOk(
                  "admin",
                  "GET",
                  "/ai/model-metering?from="
                      + Instant.now().minusSeconds(120)
                      + "&to="
                      + Instant.now().plusSeconds(2),
                  admin,
                  null)
              .rows("items");
      var failedGroup =
          meter.stream()
              .filter(
                  row ->
                      row.s("scene").equals("product_enrich")
                          && row.s("model").equals("unavailable-fixture"))
              .findFirst()
              .orElseThrow();
      assertEquals(3, failedGroup.n("failed"));
      assertEquals(3, failedGroup.n("outcome_unknown"));
      assertTrue(
          meter.stream()
              .filter(
                  row ->
                      row.s("scene").equals("product_enrich") && row.s("model").equals("offline"))
              .anyMatch(row -> row.n("input_tokens") >= 40));
      var policies = roleOk("admin", "GET", "/ai/model-routes", admin, null).rows("items");
      assertEquals(
          "open",
          policies.stream()
              .filter(row -> row.s("scene").equals("product_enrich"))
              .findFirst()
              .orElseThrow()
              .s("breaker"));
      int calls = modelCalls.get();
      roleOk("admin", "PUT", path, admin, normal.with("daily_quota_tokens", 1));
      var task = roleOk("merchant", "POST", "/agent/product-drafts", merchant, body);
      assertEquals("failed", awaitDraft(merchant, task.s("task_id")).s("status"));
      assertEquals(calls, modelCalls.get());
      assertTrue(db.list("model-hold", "platform").isEmpty());
      assertEquals(
          422,
          roleRequest("admin", "PUT", path, admin, normal.with("primary", "not-configured"))
              .getStatusCode()
              .value());
    } finally {
      roleOk("admin", "PUT", path, admin, normal);
    }
  }

  @Test
  void operationalSwitchStopsNewAgentCallsAndLeavesOtherScenesAvailable() {
    String admin = auth.token("admin", "ops").s("access_token"), buyer = login("13900001921");
    String path = "/ai/switches/buyer_chat";
    var off = d("enabled", false, "reason", "暂停合成测例");
    assertEquals(4, roleOk("admin", "GET", "/ai/switches", admin, null).rows("items").size());
    String cid = ok("POST", "/agent/conversations", buyer, d()).s("id");
    try {
      roleOk("admin", "PUT", path, admin, off);
      assertEquals(false, ok("GET", "/agent/status", buyer, null).get("available"));
      int calls = modelCalls.get();
      var refused =
          call("POST", "/agent/conversations/" + cid + "/runs", buyer, d("text", "临时暂停验收"), id());
      assertEquals(503, refused.getStatusCode().value());
      assertEquals("SCENE_DISABLED", refused.getBody().s("code"));
      var policy = modelRoutes.policy("buyer_chat");
      assertEquals(
          "SCENE_DISABLED",
          assertThrows(Fault.class, () -> modelRoutes.reserve(policy, "offline", 20)).code);
      assertTrue(AiSwitches.enabled(db, "product_enrich"));
      assertEquals(calls, modelCalls.get());
    } finally {
      roleOk("admin", "PUT", path, admin, off.with("enabled", true, "reason", "恢复合成测例"));
    }
    assertEquals(true, ok("GET", "/agent/status", buyer, null).get("available"));
  }

  @Autowired ModelRoutes modelRoutes;

  @Test
  void quotaReservationsAndHalfOpenProbesAreExclusiveAcrossConcurrentRequests() throws Exception {
    // 独立合成场景只测试调用前的仲裁，不访问外部模型。
    String scene = "budget-" + id(), model = "fixture";
    var policy = d("scene", scene, "daily_quota_tokens", 300);
    try (var pool = Executors.newFixedThreadPool(8)) {
      var start = new CountDownLatch(1);
      var contenders = new ArrayList<Future<ModelRoutes.Ticket>>();
      for (int i = 0; i < 8; i++)
        contenders.add(
            pool.submit(
                () -> {
                  start.await();
                  try {
                    return modelRoutes.reserve(policy, model, 50);
                  } catch (Fault rejected) {
                    assertEquals("MODEL_QUOTA", rejected.code);
                    return null;
                  }
                }));
      start.countDown();
      var granted = new ArrayList<ModelRoutes.Ticket>();
      for (var future : contenders) {
        var result = future.get(10, TimeUnit.SECONDS);
        if (result != null) granted.add(result);
      }
      assertEquals(1, granted.size());
      var ticket = granted.getFirst();
      assertEquals(186, ticket.output());
      var usage = new io.agentscope.core.model.ChatUsage(7, 5, 0.01);
      modelRoutes.settle(ticket.record(), usage, "succeeded");
      modelRoutes.settle(ticket.record(), usage, "succeeded");
      var budget = db.one("model-budget", scene, ticket.record().s("day"));
      assertEquals(12, budget.n("used"));
      assertEquals(0, budget.n("held"));
      var larger = policy.with("daily_quota_tokens", 100000);
      var slow = modelRoutes.reserve(larger, model, 5);
      for (int i = 0; i < 3; i++)
        modelRoutes.settle(modelRoutes.reserve(larger, model, 5).record(), null, "failed");
      // 故障窗口之前已在途的慢请求结束，不应覆盖较新的熔断决定。
      modelRoutes.settle(slow.record(), usage, "succeeded");
      assertEquals(
          "CIRCUIT_OPEN",
          assertThrows(Fault.class, () -> modelRoutes.reserve(larger, model, 5)).code);
      var circuit = db.one("model-circuit", scene, model);
      db.put(
          "model-circuit",
          scene,
          model,
          circuit.with("open_until", Instant.now().minusSeconds(1).toString()));
      var probe = modelRoutes.reserve(larger, model, 5);
      assertEquals(
          "CIRCUIT_OPEN",
          assertThrows(Fault.class, () -> modelRoutes.reserve(larger, model, 5)).code);
      modelRoutes.settle(probe.record(), usage, "succeeded");
      var resumed = modelRoutes.reserve(larger, model, 5);
      modelRoutes.settle(resumed.record(), usage, "succeeded");
      assertEquals(0, db.one("model-budget", scene, ticket.record().s("day")).n("held"));
    }
  }

  @Test
  void merchantDraftRequiresLiteralEvidenceAndExplicitAdoption() throws Exception {
    String merchant = auth.token("merchant", "s-voyage").s("access_token"),
        other = auth.token("merchant", "s-other").s("access_token");
    var body = d("title", "棉布旅行袋", "category_id", "c-travel");
    var headers = new HttpHeaders();
    headers.setBearerAuth(merchant);
    headers.set("Idempotency-Key", id());
    String path = "/api/merchant/v1/agent/product-drafts";
    var entity = new HttpEntity<>(body, headers);
    String task = http.postForEntity(path, entity, Doc.class).getBody().s("task_id");
    assertFalse(task.isBlank());
    assertEquals(task, http.postForEntity(path, entity, Doc.class).getBody().s("task_id"));
    assertEquals(
        409,
        http.postForEntity(path, new HttpEntity<>(body.with("title", "不同请求"), headers), Doc.class)
            .getStatusCode()
            .value());
    var good = awaitDraft(merchant, task);
    assertEquals("succeeded", good.s("status"), good::toString);
    var first = good.rows("suggestions").getFirst();
    assertEquals("subtitle", first.s("field"));
    assertEquals("棉布", first.s("evidence"));
    assertEquals("", first.s("current"));
    assertEquals(
        404,
        roleRequest("merchant", "GET", "/agent/product-drafts/" + task, other, null)
            .getStatusCode()
            .value());
    assertEquals(
        404,
        roleRequest(
                "merchant", "POST", "/agent/product-drafts", other, body.with("spu_id", "P1001"))
            .getStatusCode()
            .value());
    var bad =
        roleOk("merchant", "POST", "/agent/product-drafts", merchant, body.with("title", "无依据样本"));
    var rejected = awaitDraft(merchant, bad.s("task_id"));
    assertEquals("failed", rejected.s("status"));
    assertFalse(rejected.containsKey("suggestions"));
  }

  private Doc awaitDraft(String merchant, String task) throws InterruptedException {
    long timeout = System.nanoTime() + TimeUnit.SECONDS.toNanos(10);
    Doc view;
    do {
      view = roleOk("merchant", "GET", "/agent/product-drafts/" + task, merchant, null);
      if (!view.s("status").equals("running")) return view;
      Thread.sleep(20);
    } while (System.nanoTime() < timeout);
    throw new AssertionError("未完成补全任务 " + task);
  }

  @Autowired Auth auth;

  ResponseEntity<Doc> roleRequest(String side, String method, String path, String token, Doc body) {
    var headers = new HttpHeaders();
    headers.setBearerAuth(token);
    headers.set("Idempotency-Key", id());
    return http.exchange(
        "/api/" + side + "/v1" + path,
        HttpMethod.valueOf(method),
        new HttpEntity<>(body, headers),
        Doc.class);
  }

  Doc roleOk(String side, String method, String path, String token, Doc body) {
    var res = roleRequest(side, method, path, token, body);
    assertTrue(res.getStatusCode().is2xxSuccessful(), res::toString);
    return res.getBody();
  }

  @Test
  void revisedProductStaysPrivateUntilApprovedAndCheckoutRevalidatesListing() {
    String shop = "s-voyage",
        merchant = auth.token("merchant", shop).s("access_token"),
        admin = auth.token("admin", "ops").s("access_token");
    var input =
        d(
            "title",
            "演示新品证据一",
            "category_id",
            "c-travel",
            "images",
            List.of("travel-set"),
            "attributes",
            d("材料", "棉"),
            "spec_dims",
            List.of(),
            "skus",
            List.of(d("spec", d(), "price_cents", 1350, "stock", 4)),
            "shipping_template_id",
            "default");
    var draft = roleOk("merchant", "POST", "/products", merchant, input);
    String pid = draft.s("id"),
        path = "/products/" + pid,
        sku = draft.rows("skus").getFirst().s("id");
    assertEquals(404, call("GET", path, null, null, id()).getStatusCode().value());
    var audit =
        roleOk("merchant", "POST", path + "/submit", merchant, d("version", draft.n("version")));
    var accept =
        d("decision", "approve", "spu_ids", List.of(pid), "versions", d(pid, audit.s("version")));
    roleOk("admin", "POST", "/products/audit", admin, accept);
    assertEquals(404, call("GET", path, null, null, id()).getStatusCode().value());
    roleOk("merchant", "POST", "/products/batch/on-shelf", merchant, d("ids", List.of(pid)));
    assertEquals(input.s("title"), ok("GET", path, null, null).s("title"));
    var edit = roleOk("merchant", "GET", path, merchant, null);
    var pending = roleOk("merchant", "PUT", path, merchant, edit.with("title", "演示新品证据二"));
    assertEquals(input.s("title"), ok("GET", path, null, null).s("title"));
    assertEquals(
        412,
        roleRequest("admin", "POST", "/products/audit", admin, accept).getStatusCode().value());
    var review = roleOk("admin", "GET", path + "/audit", admin, null);
    var stamp = review.obj("revision").get("submitted_at_ms");
    office.adjust(shop, sku, -1, "测试审核期间库存变化");
    roleOk(
        "admin",
        "POST",
        "/products/audit",
        admin,
        accept.with(
            "versions", d(pid, pending.s("version")), "revision_submitted_at_ms", d(pid, stamp)));
    assertEquals(3, catalog.sku(sku).n("stock"));
    assertEquals("演示新品证据二", ok("GET", path, null, null).s("title"));
    var skuRows =
        roleOk("merchant", "GET", "/products/skus?ids=" + pid, merchant, null).rows("items");
    assertEquals(sku, skuRows.getFirst().s("sku_id"));
    var priceResult =
        roleOk(
            "merchant",
            "POST",
            "/products/batch/price",
            merchant,
            d(
                "items",
                List.of(
                    d("sku_id", sku, "price_cents", 1400),
                    d("sku_id", "unknown", "price_cents", 1))));
    assertEquals(true, priceResult.rows("results").getFirst().get("ok"));
    assertEquals("NOT_FOUND", priceResult.rows("results").getLast().s("code"));
    assertEquals(1400, catalog.sku(sku).n("price_cents"));
    roleOk("admin", "POST", path + "/takedown", admin, d("reason", "库存资料核对"));
    assertEquals(404, call("GET", path, null, null, id()).getStatusCode().value());
    assertEquals(
        409,
        roleRequest(
                "merchant", "POST", "/products/batch/on-shelf", merchant, d("ids", List.of(pid)))
            .getStatusCode()
            .value());
    roleOk("admin", "POST", path + "/restore", admin, d("reason", "运营复核完成"));
    assertEquals(pid, ok("GET", path, null, null).s("id"));
    String buyer = login("13900000019");
    ok("POST", "/me/addresses", buyer, d("receiver", "验收", "detail", "测试路", "region", "上海"));
    ok("POST", "/cart/items", buyer, d("sku_id", sku, "quantity", 1));
    var session = ok("POST", "/checkout/sessions", buyer, d("source", "cart"));
    roleOk("merchant", "POST", "/products/batch/off-shelf", merchant, d("ids", List.of(pid)));
    assertEquals(
        "off_shelf",
        ok("GET", "/cart", buyer, null).rows("invalid").getFirst().s("invalid_reason"));
    assertEquals(
        409,
        call(
                "POST",
                "/orders",
                buyer,
                d("checkout_session_id", session.s("id"), "version", session.s("version")),
                id())
            .getStatusCode()
            .value());
    assertEquals(3, catalog.sku(sku).n("stock"));
  }

  @Test
  void shippingFeeAndImageReceiptsSurviveRetriesAndStayShopScoped() throws Exception {
    String shop = "s-voyage",
        merchant = auth.token("merchant", shop).s("access_token"),
        other = auth.token("merchant", "s-other").s("access_token");
    var out = new java.io.ByteArrayOutputStream();
    javax.imageio.ImageIO.write(
        new java.awt.image.BufferedImage(1, 1, java.awt.image.BufferedImage.TYPE_INT_RGB),
        "png",
        out);
    byte[] picture = out.toByteArray();
    var presign =
        roleOk(
            "merchant",
            "POST",
            "/uploads/presign",
            merchant,
            d("content_type", "image/png", "size", picture.length));
    var h = new HttpHeaders();
    h.setBearerAuth(other);
    h.setContentType(MediaType.IMAGE_PNG);
    h.set("Idempotency-Key", id());
    String upload = presign.s("upload_url");
    assertEquals(
        404,
        http.exchange(upload, HttpMethod.PUT, new HttpEntity<>(picture, h), Doc.class)
            .getStatusCode()
            .value());
    h.setBearerAuth(merchant);
    for (int i = 0; i < 2; i++) {
      var r = http.exchange(upload, HttpMethod.PUT, new HttpEntity<>(picture, h), Doc.class);
      assertEquals(201, r.getStatusCode().value());
    }
    String publicUrl = presign.s("url");
    assertArrayEquals(picture, http.getForObject(publicUrl, byte[].class));
    h.set("Idempotency-Key", id());
    var license =
        http.exchange(
                "/api/merchant/v1/onboarding/licenses",
                HttpMethod.POST,
                new HttpEntity<>(picture, h),
                Doc.class)
            .getBody()
            .s("key");
    assertEquals(
        404, http.getForEntity(Images.PUBLIC_PATH + license, String.class).getStatusCode().value());
    assertEquals(
        404,
        roleRequest("merchant", "GET", "/onboarding/licenses/" + license, other, null)
            .getStatusCode()
            .value());
    var fee =
        d(
            "name",
            "演示计重模板",
            "charge_by",
            "weight",
            "first_unit",
            1,
            "first_cents",
            600,
            "extra_unit",
            1,
            "extra_cents",
            200,
            "excluded_regions",
            List.of("不配送地区"));
    var tmpl = roleOk("merchant", "POST", "/shop/shipping-templates", merchant, fee);
    var body =
        d(
            "title",
            "演示配送商品",
            "category_id",
            "c-travel",
            "images",
            List.of(publicUrl),
            "spec_dims",
            List.of(),
            "skus",
            List.of(d("spec", d(), "price_cents", 1500, "stock", 20, "weight_g", 800)),
            "shipping_template_id",
            tmpl.s("id"));
    assertEquals(
        404,
        roleRequest(
                "merchant",
                "POST",
                "/products",
                other,
                body.with("shipping_template_id", "default"))
            .getStatusCode()
            .value());
    var prod = roleOk("merchant", "POST", "/products", merchant, body);
    String pid = prod.s("id"), sku = prod.rows("skus").getFirst().s("id");
    var pending =
        roleOk(
            "merchant",
            "POST",
            "/products/" + pid + "/submit",
            merchant,
            d("version", prod.s("version")));
    String admin = auth.token("admin", "ops").s("access_token");
    roleOk(
        "admin",
        "POST",
        "/products/audit",
        admin,
        d(
            "spu_ids",
            List.of(pid),
            "versions",
            d(pid, pending.s("version")),
            "decision",
            "approve"));
    roleOk("merchant", "POST", "/products/batch/on-shelf", merchant, d("ids", List.of(pid)));
    String buyer = login("13900000020");
    ok("POST", "/me/addresses", buyer, d("receiver", "演示", "region", "上海", "detail", "演示路"));
    var buy = d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 3)));
    var session = ok("POST", "/checkout/sessions", buyer, buy);
    assertEquals(1000, session.obj("price").n("shipping_cents"));
    assertEquals(5500, session.obj("price").n("payable_cents"));
    var updated = fee.with("first_cents", 700);
    roleOk("merchant", "PUT", "/shop/shipping-templates/" + tmpl.s("id"), merchant, updated);
    assertEquals(
        409,
        call(
                "POST",
                "/orders",
                buyer,
                d("checkout_session_id", session.s("id"), "version", session.s("version")),
                id())
            .getStatusCode()
            .value());
    assertEquals(20, catalog.sku(sku).n("stock"));
    session = ok("POST", "/checkout/sessions", buyer, buy);
    var order =
        ok(
            "POST",
            "/orders",
            buyer,
            d("checkout_session_id", session.s("id"), "version", session.s("version")));
    assertEquals(5600, order.n("pay_cents"));
    assertEquals(
        1100,
        ok("GET", "/orders/" + order.rows("orders").getFirst().s("order_no"), buyer, null)
            .obj("price")
            .n("shipping_cents"));
    assertEquals(
        409,
        roleRequest(
                "merchant", "DELETE", "/shop/shipping-templates/" + tmpl.s("id"), merchant, null)
            .getStatusCode()
            .value());
  }

  Doc staffLogin(String account, String password) {
    var captcha = http.getForObject("/api/merchant/v1/auth/captcha", Doc.class);
    String svg =
        new String(
            Base64.getDecoder().decode(captcha.s("image").split(",")[1]),
            java.nio.charset.StandardCharsets.UTF_8);
    var match = java.util.regex.Pattern.compile(">(\\d{6})<").matcher(svg);
    assertTrue(match.find());
    var res =
        http.postForEntity(
            "/api/merchant/v1/auth/sessions",
            d(
                "account",
                account,
                "password",
                password,
                "captcha_id",
                captcha.s("captcha_id"),
                "captcha_code",
                match.group(1)),
            Doc.class);
    assertTrue(res.getStatusCode().is2xxSuccessful());
    return res.getBody();
  }

  @Test
  void visitsUseFirstSourcePerShopAndShanghaiDay() {
    String shop = "s-voyage",
        merchant = auth.token("merchant", shop).s("access_token"),
        day = LocalDate.now(ZoneId.of("Asia/Shanghai")).toString();
    String route = "/data/trends?from=" + day + "&to=" + day;
    var before = roleOk("merchant", "GET", route, merchant, null);
    String path = "/api/buyer/v1/products/P1001/views";
    var response = http.postForEntity(path, d("source", "search"), Void.class);
    assertEquals(204, response.getStatusCode().value());
    var cookie = response.getHeaders().getFirst("Set-Cookie");
    assertNotNull(cookie);
    assertTrue(cookie.contains("HttpOnly"));
    var headers = new HttpHeaders();
    headers.set("Cookie", cookie.split(";", 2)[0]);
    assertEquals(
        204,
        http.postForEntity(path, new HttpEntity<>(d("source", "feed"), headers), Void.class)
            .getStatusCode()
            .value());
    var after = roleOk("merchant", "GET", route, merchant, null);
    assertEquals(before.obj("summary").n("visitors") + 1, after.obj("summary").n("visitors"));
    assertEquals(1, after.rows("items").size());
    assertTrue(after.rows("sources").stream().anyMatch(row -> row.s("source").equals("搜索")));
    assertEquals(
        422,
        roleRequest("merchant", "GET", "/data/trends?from=2000-01-01&to=" + day, merchant, null)
            .getStatusCode()
            .value());
  }

  @Test
  void paymentBillReportsIndependentLedgerChannelAndAmountDifferences() {
    String admin = auth.token("admin", "ops").s("access_token"), channel = "fixture_bill";
    LocalDate day = LocalDate.of(2025, 3, 6);
    String at = day.atStartOfDay(ShopAnalytics.ZONE).plusHours(12).toInstant().toString();
    for (String id : List.of("bill-A", "bill-B", "bill-C")) {
      db.put(
          "payment",
          "platform",
          id,
          d(
              "payment_no",
              id,
              "trade_no",
              "t-" + id,
              "channel",
              channel,
              "channel_txn_no",
              "c-" + id,
              "amount_cents",
              100,
              "paid_at",
              at));
      db.put(
          "payment-posting",
          "platform",
          id,
          d(
              "trade_no",
              "t-" + id,
              "channel",
              channel,
              "amount_cents",
              id.equals("bill-C") ? 98 : 100));
    }
    var lines =
        List.of(
            d("payment_no", "bill-A", "channel_txn_no", "c-bill-A", "amount_cents", 100),
            d("payment_no", "bill-C", "channel_txn_no", "unknown", "amount_cents", 99),
            d("payment_no", "bill-D", "channel_txn_no", "extra", "amount_cents", 150));
    var body = d("business_day", day.toString(), "channel", channel, "rows", lines);
    String path = "/finance/payment-reconciliation";
    var report = roleOk("admin", "POST", path, admin, body);
    assertEquals(3, report.n("platform_count"));
    assertEquals(3, report.n("channel_count"));
    assertEquals(
        List.of(
            "platform_only",
            "amount_mismatch",
            "channel_txn_mismatch",
            "ledger_mismatch",
            "channel_only"),
        report.rows("differences").stream().map(row -> row.s("kind")).toList());
    String history = path + "?channel=" + channel + "&business_day=" + day;
    assertEquals(
        report.s("report_id"),
        roleOk("admin", "GET", history, admin, null).obj("report").s("report_id"));
    var evidence =
        d(
            "channel",
            channel,
            "business_day",
            day.toString(),
            "payment_no",
            "bill-C",
            "kind",
            "ledger_mismatch",
            "reason",
            "已核实合成凭证");
    String resolve = path + "/" + report.s("report_id") + "/resolve";
    var checked = roleOk("admin", "POST", resolve, admin, evidence);
    assertEquals(
        1, checked.rows("differences").stream().filter(d -> d.containsKey("resolved_by")).count());
    assertEquals(
        409, roleRequest("admin", "POST", resolve, admin, evidence).getStatusCode().value());
    var fresh = roleOk("admin", "POST", path, admin, body);
    assertNotEquals(report.s("report_id"), fresh.s("report_id"));
    assertEquals(
        409, roleRequest("admin", "POST", resolve, admin, evidence).getStatusCode().value());
    assertFalse(fresh.rows("differences").stream().anyMatch(d -> d.containsKey("resolved_by")));
    assertEquals(
        422,
        roleRequest(
                "admin",
                "POST",
                path,
                admin,
                body.with("rows", List.of(lines.getFirst(), lines.getFirst())))
            .getStatusCode()
            .value());
    assertEquals(
        422,
        roleRequest(
                "admin",
                "POST",
                path,
                admin,
                body.with("business_day", LocalDate.now(ShopAnalytics.ZONE).toString()))
            .getStatusCode()
            .value());
  }

  @Test
  void quoteAndCheckoutChooseTheBetterCouponCombinationAndHonorAnExplicitOptOut() {
    String buyer = login("13900001838"), shop = "s-voyage", sku = "P1001-S1";
    String owner = auth.sessions.access("buyer", buyer).s("owner");
    int gross = catalog.sku(sku).n("price_cents");
    var body =
        d(
            "title",
            "自动选券验收",
            "kind",
            "full_reduction",
            "threshold_cents",
            gross,
            "value",
            10,
            "total",
            5,
            "per_user_limit",
            1,
            "valid_from",
            Instant.now().minusSeconds(60).toString(),
            "valid_to",
            Instant.now().plusSeconds(600).toString());
    String merchant = auth.token("merchant", shop).s("access_token"),
        admin = auth.token("admin", "ops").s("access_token");
    var shopTemplate = roleOk("merchant", "POST", "/coupons/templates", merchant, body);
    ok("POST", "/coupons/" + shopTemplate.s("id") + "/claims", buyer, d());
    var platform = roleOk("admin", "POST", "/campaigns/coupons", admin, body.with("value", 100));
    roleOk("admin", "POST", "/campaigns/coupons/" + platform.s("id") + "/activate", admin, d());
    var coupon = ok("POST", "/coupons/" + platform.s("id") + "/claims", buyer, d());
    var cart = d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 1)));
    var quote = ok("POST", "/pricing/quote", buyer, cart);
    assertEquals(gross - 100, quote.n("after_coupon_cents"));
    assertTrue(db.list("checkout", owner).isEmpty());
    var checkout = ok("POST", "/checkout/sessions", buyer, cart);
    assertEquals(100, checkout.obj("price").n("platform_discount_cents"));
    assertEquals(0, checkout.obj("price").n("shop_discount_cents"));
    assertEquals(coupon.s("id"), checkout.s("selected_platform_coupon_id"));
    String path = "/checkout/sessions/" + checkout.s("id");
    var declined =
        ok("PATCH", path, buyer, d("version", checkout.s("version"), "platform_coupon_id", null));
    assertEquals(gross, declined.obj("price").n("payable_cents"));
    var remarked =
        ok("PATCH", path, buyer, d("version", declined.s("version"), "remarks", d(shop, "请打包")));
    assertEquals(gross, remarked.obj("price").n("payable_cents"));
    assertTrue(db.list("coupon", owner).stream().allMatch(c -> c.s("status").equals("unused")));
  }

  @Test
  void fullValuePlatformCouponLeavesOneCentPerShopAndLocksTheSameDiscount() {
    String buyer = login("13900001836"), admin = auth.token("admin", "ops").s("access_token");
    var selected = new LinkedHashMap<String, Doc>();
    for (var p : catalog.assortment(true)) {
      if (selected.containsKey(p.s("shop_id"))) continue;
      for (var row : p.rows("skus")) {
        var sku = catalog.sku(row.s("id"));
        if (sku.n("stock") > 1 && sku.n("price_cents") > 1) {
          selected.put(p.s("shop_id"), sku);
          break;
        }
      }
      if (selected.size() == 2) break;
    }
    assertEquals(2, selected.size());
    int gross = selected.values().stream().mapToInt(s -> s.n("price_cents")).sum();
    var template =
        roleOk(
            "admin",
            "POST",
            "/campaigns/coupons",
            admin,
            d(
                "title",
                "跨店足额抵扣",
                "kind",
                "full_reduction",
                "value",
                gross,
                "threshold_cents",
                gross,
                "total",
                4,
                "per_user_limit",
                1,
                "valid_from",
                Instant.now().minusSeconds(60).toString(),
                "valid_to",
                Instant.now().plusSeconds(600).toString()));
    roleOk("admin", "POST", "/campaigns/coupons/" + template.s("id") + "/activate", admin, d());
    var coupon = ok("POST", "/coupons/" + template.s("id") + "/claims", buyer, d());
    ok("POST", "/me/addresses", buyer, d("receiver", "验收", "region", "北京", "detail", "测试地址"));
    var session =
        ok(
            "POST",
            "/checkout/sessions",
            buyer,
            d(
                "source",
                "buy_now",
                "items",
                selected.values().stream()
                    .map(s -> d("sku_id", s.s("id"), "quantity", 1))
                    .toList()));
    var priced =
        ok(
            "PATCH",
            "/checkout/sessions/" + session.s("id"),
            buyer,
            d("version", session.s("version"), "platform_coupon_id", coupon.s("id")));
    assertEquals(gross - 2, priced.obj("price").n("platform_discount_cents"));
    var order =
        ok(
            "POST",
            "/orders",
            buyer,
            d("checkout_session_id", session.s("id"), "version", priced.s("version")));
    for (var suborder : order.rows("orders")) {
      var detail = ok("GET", "/orders/" + suborder.s("order_no"), buyer, null);
      assertEquals(1, detail.rows("lines").getFirst().n("pay_cents"));
    }
    assertEquals(
        gross - 2,
        ok("GET", "/me/coupons?status=locked", buyer, null)
            .rows("items")
            .getFirst()
            .n("discount_cents"));
  }

  @Test
  void platformCouponSplitsEveryCentAcrossShopsAndReversesFundingOnRefund() {
    String admin = auth.token("admin", "ops").s("access_token"), buyer = login("13900001015");
    var body =
        d(
            "title",
            "跨店平台活动",
            "kind",
            "full_reduction",
            "threshold_cents",
            102,
            "value",
            101,
            "total",
            8,
            "per_user_limit",
            1,
            "valid_from",
            Instant.now().minusSeconds(30).toString(),
            "valid_to",
            Instant.now().plusSeconds(3600).toString());
    var template = roleOk("admin", "POST", "/campaigns/coupons", admin, body);
    String templateId = template.s("id"), claimPath = "/coupons/" + templateId + "/claims";
    assertEquals(409, call("POST", claimPath, buyer, d(), id()).getStatusCode().value());
    var recovered =
        roleOk(
            "admin",
            "GET",
            "/campaigns/operations/platform_coupon/" + template.s("operation_id"),
            admin,
            null);
    assertEquals(templateId, recovered.s("id"));
    assertEquals(true, recovered.get("can_activate"));
    roleOk("admin", "POST", "/campaigns/coupons/" + templateId + "/activate", admin, d());
    String coupon = ok("POST", claimPath, buyer, d()).s("id");
    var skus = new LinkedHashMap<String, String>();
    for (var product : catalog.products.values()) {
      if (skus.containsKey(product.s("shop_id"))) continue;
      for (var sku : product.rows("skus"))
        if (sku.n("price_cents") >= 200 && catalog.sku(sku.s("id")).n("stock") >= 2) {
          skus.put(product.s("shop_id"), sku.s("id"));
          break;
        }
      if (skus.size() == 2) break;
    }
    assertEquals(2, skus.size());
    var selectedShop = skus.keySet().iterator().next();
    String merchant = auth.token("merchant", selectedShop).s("access_token");
    var shopTemplate =
        roleOk(
            "merchant",
            "POST",
            "/coupons/templates",
            merchant,
            body.with("title", "叠加店铺券", "value", 1));
    var shopCoupon = ok("POST", "/coupons/" + shopTemplate.s("id") + "/claims", buyer, d());
    var before = new HashMap<String, Long>();
    skus.keySet()
        .forEach(
            shop ->
                before.put(shop, SettlementCycles.amount(office.finance(shop), "pending_cents")));
    ok("POST", "/me/addresses", buyer, d("receiver", "测试收件人", "region", "北京", "detail", "测试地点"));
    var checkout =
        ok(
            "POST",
            "/checkout/sessions",
            buyer,
            d(
                "source",
                "buy_now",
                "items",
                skus.values().stream().map(sku -> d("sku_id", sku, "quantity", 1)).toList()));
    var discounted =
        ok(
            "PATCH",
            "/checkout/sessions/" + checkout.s("id"),
            buyer,
            d(
                "version",
                checkout.s("version"),
                "platform_coupon_id",
                coupon,
                "shop_coupons",
                d(selectedShop, shopCoupon.s("id"))));
    assertEquals(
        101, discounted.rows("shops").stream().mapToInt(g -> g.n("platform_discount_cents")).sum());
    assertEquals(1, discounted.obj("price").n("shop_discount_cents"));
    var placed =
        ok(
            "POST",
            "/orders",
            buyer,
            d("checkout_session_id", checkout.s("id"), "version", discounted.s("version")));
    assertEquals(
        discounted.obj("price").n("payable_cents"),
        placed.rows("orders").stream().mapToInt(r -> r.n("pay_cents")).sum());
    ok(
        "POST",
        "/trades/" + placed.s("trade_no") + "/payments",
        buyer,
        d("channel", "mockpay_wallet"));
    assertEquals(1, db.one("template", "platform", templateId).n("used"));
    for (var row : placed.rows("orders")) {
      var order = ok("GET", "/orders/" + row.s("order_no"), buyer, null);
      String shop = order.obj("shop").s("id");
      var line = order.rows("lines").getFirst();
      assertEquals(
          order.n("pay_cents") + order.n("subsidy_cents") - order.n("commission_cents"),
          SettlementCycles.amount(office.finance(shop), "pending_cents") - before.get(shop));
      assertEquals(
          line.n("price_cents") - line.n("shop_discount_cents"),
          line.n("pay_cents") + line.n("platform_discount_cents"));
      var refund =
          ok(
              "POST",
              "/aftersales",
              buyer,
              d(
                  "order_item_id",
                  line.s("id"),
                  "type",
                  "refund_only",
                  "quantity",
                  1,
                  "reason",
                  "活动验收",
                  "amount_cents",
                  line.n("pay_cents")));
      returns.merchant(shop, refund.s("as_no"), "approve", d(), id());
      assertEquals(
          before.get(shop).longValue(),
          SettlementCycles.amount(office.finance(shop), "pending_cents"));
      assertEquals(0, ok("GET", "/orders/" + row.s("order_no"), buyer, null).n("subsidy_cents"));
    }
  }

  @Test
  void productScopedCouponOnlyReducesEligibleRefundableLines() {
    String shop = "s-voyage",
        merchant = auth.token("merchant", shop).s("access_token"),
        buyer = login("13900001835");
    var other =
        catalog.assortment(true).stream()
            .filter(p -> p.s("shop_id").equals(shop) && !p.s("id").equals("P1001"))
            .flatMap(p -> p.rows("skus").stream())
            .map(s -> catalog.sku(s.s("id")))
            .filter(s -> s.n("stock") > 0)
            .findFirst()
            .orElseThrow();
    var template =
        roleOk(
            "merchant",
            "POST",
            "/coupons/templates",
            merchant,
            d(
                "title",
                "旅行套装专享",
                "kind",
                "full_reduction",
                "value",
                101,
                "threshold_cents",
                102,
                "total",
                10,
                "per_user_limit",
                1,
                "valid_from",
                Instant.now().minusSeconds(60).toString(),
                "valid_to",
                Instant.now().plusSeconds(600).toString(),
                "product_ids",
                List.of("P1001")));
    var coupon = ok("POST", "/coupons/" + template.s("id") + "/claims", buyer, d());
    ok("POST", "/me/addresses", buyer, d("receiver", "验收", "region", "北京", "detail", "测试地址"));
    var checkout =
        ok(
            "POST",
            "/checkout/sessions",
            buyer,
            d(
                "source",
                "buy_now",
                "items",
                List.of(
                    d("sku_id", "P1001-S1", "quantity", 1),
                    d("sku_id", other.s("id"), "quantity", 1),
                    d("sku_id", "P1001-S2", "quantity", 1))));
    var selected =
        ok(
            "PATCH",
            "/checkout/sessions/" + checkout.s("id"),
            buyer,
            d("version", checkout.s("version"), "shop_coupons", d(shop, coupon.s("id"))));
    var placed =
        ok(
            "POST",
            "/orders",
            buyer,
            d("checkout_session_id", checkout.s("id"), "version", selected.s("version")));
    var order = ok("GET", "/orders/" + placed.rows("orders").getFirst().s("order_no"), buyer, null);
    for (var lines :
        List.of(order.rows("lines"), selected.rows("shops").getFirst().rows("lines"))) {
      assertEquals(
          0,
          lines.stream()
              .filter(l -> l.s("sku_id").equals(other.s("id")))
              .findFirst()
              .orElseThrow()
              .n("discount_cents"));
      assertEquals(
          101,
          lines.stream()
              .filter(l -> l.s("product_id").equals("P1001"))
              .mapToInt(l -> l.n("discount_cents"))
              .sum());
    }
    ok(
        "POST",
        "/trades/" + placed.s("trade_no") + "/payments",
        buyer,
        d("channel", "mockpay_wallet"));
    var excluded =
        order.rows("lines").stream()
            .filter(l -> l.s("sku_id").equals(other.s("id")))
            .findFirst()
            .orElseThrow();
    var refund =
        ok(
            "POST",
            "/aftersales",
            buyer,
            d(
                "order_item_id",
                excluded.s("id"),
                "type",
                "refund_only",
                "quantity",
                1,
                "reason",
                "按行核对",
                "amount_cents",
                other.n("price_cents")));
    returns.merchant(shop, refund.s("as_no"), "approve", d(), id());
  }

  @Test
  void couponMetricsCountPaymentAndReleaseUnpaidReservations() {
    String shop = "s-voyage",
        merchant = auth.token("merchant", shop).s("access_token"),
        buyer = login("13900001013");
    var template =
        roleOk(
            "merchant",
            "POST",
            "/coupons/templates",
            merchant,
            d(
                "title",
                "验收券",
                "kind",
                "full_reduction",
                "value",
                1,
                "threshold_cents",
                2,
                "per_user_limit",
                1,
                "total",
                10,
                "valid_from",
                Instant.now().minusSeconds(120).toString(),
                "valid_to",
                Instant.now().plusSeconds(3600).toString()));
    String id = template.s("id"), stat = "/coupons/templates/" + id + "/stats";
    var coupon = ok("POST", "/coupons/" + id + "/claims", buyer, d());
    ok("POST", "/me/addresses", buyer, d("receiver", "验收", "region", "北京", "detail", "测试地址"));
    for (boolean pay : List.of(false, true)) {
      var checkout =
          ok(
              "POST",
              "/checkout/sessions",
              buyer,
              d("source", "buy_now", "items", List.of(d("sku_id", "P1001-S1", "quantity", 1))));
      var selected =
          ok(
              "PATCH",
              "/checkout/sessions/" + checkout.s("id"),
              buyer,
              d("version", checkout.s("version"), "shop_coupons", d(shop, coupon.s("id"))));
      var order =
          ok(
              "POST",
              "/orders",
              buyer,
              d("checkout_session_id", checkout.s("id"), "version", selected.s("version")));
      assertEquals(0, roleOk("merchant", "GET", stat, merchant, null).n("used"));
      assertEquals(
          1, ok("GET", "/me/coupons?status=locked", buyer, null).obj("counts").n("locked"));
      if (pay)
        ok(
            "POST",
            "/trades/" + order.s("trade_no") + "/payments",
            buyer,
            d("channel", "mockpay_wallet"));
      else
        ok(
            "POST",
            "/orders/" + order.rows("orders").getFirst().s("order_no") + "/cancel",
            buyer,
            d());
    }
    var ranking = roleOk("merchant", "GET", "/data/product-ranking?by=sales", merchant, null);
    assertTrue(
        ranking.rows("items").stream()
            .anyMatch(row -> row.s("product_id").equals("P1001") && row.n("sales") > 0));
    var stats = roleOk("merchant", "GET", stat, merchant, null);
    assertEquals(1, stats.n("claimed"));
    assertEquals(1, stats.n("used"));
    assertEquals(1, stats.n("discount_cents"));
    assertEquals(1, stats.rows("daily").getFirst().n("used"));
    assertEquals(
        404,
        roleRequest(
                "merchant", "GET", stat, auth.token("merchant", "s-other").s("access_token"), null)
            .getStatusCode()
            .value());
  }

  @Test
  void merchantStreamResumesWithinShopAndNeverReplaysRolledBackEvents() throws Exception {
    String shop = "stream-shop-" + id();
    String token = auth.token("merchant", shop).s("access_token");
    db.write(
        () -> {
          MerchantEvents.append(db, shop, "new_order", "paid-before-disconnect");
          MerchantEvents.append(db, "other-stream-shop", "new_order", "other-shop-ref");
          MerchantEvents.append(db, shop, "new_aftersale", "opened-while-disconnected");
          return null;
        });
    assertThrows(
        Fault.class,
        () ->
            db.write(
                () -> {
                  MerchantEvents.append(db, shop, "new_order", "rolled-back-order");
                  throw Fault.conflict("回滚合成付款");
                }));
    assertEquals(2, MerchantEvents.latest(db, shop));
    var url = URI.create(http.getRootUri() + "/api/merchant/v1/events").toURL();
    var connection = (HttpURLConnection) url.openConnection();
    connection.setReadTimeout(6000);
    connection.setConnectTimeout(4000);
    connection.setRequestProperty("Authorization", "Bearer " + token);
    connection.setRequestProperty("Last-Event-ID", "1");
    try (var reader =
        new java.io.BufferedReader(
            new java.io.InputStreamReader(
                connection.getInputStream(), java.nio.charset.StandardCharsets.UTF_8))) {
      assertEquals("ready", eventFrame(reader).s("type"));
      var next = eventFrame(reader);
      assertEquals("new_aftersale", next.s("type"));
      assertEquals(2, next.n("seq"));
      assertEquals("opened-while-disconnected", next.s("ref"));
    } finally {
      connection.disconnect();
    }
    var headers = new HttpHeaders();
    headers.setBearerAuth(token);
    headers.set("Last-Event-ID", "3");
    assertEquals(
        422,
        http.exchange(
                "/api/merchant/v1/events", HttpMethod.GET, new HttpEntity<>(headers), String.class)
            .getStatusCode()
            .value());
  }

  private static Doc eventFrame(java.io.BufferedReader reader) throws java.io.IOException {
    for (String line; (line = reader.readLine()) != null; )
      if (line.startsWith("data:")) return parse(line.substring(5));
    throw new java.io.EOFException("通知流未返回数据帧");
  }

  @Test
  void shopRenamingUsesASeparateReviewVersion() {
    String shop =
        catalog.shops.keySet().stream()
            .filter(id -> !id.equals("s-voyage"))
            .findFirst()
            .orElseThrow();
    String owner = auth.token("merchant", shop).s("access_token"),
        admin = auth.token("admin", "ops").s("access_token");
    String original = roleOk("merchant", "GET", "/shop/profile", owner, null).s("name");
    var changed =
        roleOk("merchant", "PUT", "/shop/profile", owner, d("name", "新门店名称A", "intro", "经营户外装备"));
    assertEquals(original, changed.s("name"));
    assertEquals("新门店名称A", changed.s("pending_name"));
    assertFalse(ok("GET", "/shops/" + shop, null, null).containsKey("pending_name"));
    var pending =
        roleOk("admin", "GET", "/shop-name-reviews", admin, null).rows("items").getFirst();
    roleOk("merchant", "PUT", "/shop/profile", owner, d("name", "新门店名称B", "intro", "经营户外装备"));
    String decision = "/shop-name-reviews/" + shop + "/decision";
    assertEquals(
        412,
        roleRequest(
                "admin",
                "POST",
                decision,
                admin,
                d("revision", pending.s("revision"), "decision", "approve"))
            .getStatusCode()
            .value());
    var current =
        roleOk("admin", "GET", "/shop-name-reviews", admin, null).rows("items").getFirst();
    roleOk(
        "admin",
        "POST",
        decision,
        admin,
        d("revision", current.s("revision"), "decision", "approve"));
    assertEquals("新门店名称B", ok("GET", "/shops/" + shop, null, null).s("name"));
  }

  @Test
  void limitedAdminRequiresTotpAndLosesSessionsWhenGrantsChange() throws Exception {
    String root = auth.token("admin", "ops").s("access_token");
    var role =
        roleOk(
            "admin",
            "POST",
            "/system/roles",
            root,
            d("name", "只读订单", "permissions", List.of("order:view")));
    var staff =
        roleOk(
            "admin",
            "POST",
            "/system/staff",
            root,
            d("name", "订单专员", "username", "order_reader", "role_ids", List.of(role.s("id"))));
    var secret = staff.s("totp_secret");
    var pass = staff.s("initial_password");
    assertFalse(secret.isBlank());
    assertFalse(pass.isBlank());
    var authBody = d("username", "order_reader", "password", pass, "totp", fixtureOtp(secret));
    String path = "/api/admin/v1/auth/sessions";
    assertEquals(
        401,
        http.postForEntity(path, authBody.with("totp", "invalid"), Doc.class)
            .getStatusCode()
            .value());
    var result = http.postForEntity(path, authBody, Doc.class);
    assertEquals(200, result.getStatusCode().value());
    String token = result.getBody().s("access_token");
    assertEquals(401, http.postForEntity(path, authBody, Doc.class).getStatusCode().value());
    assertEquals(
        List.of("order:view"), roleOk("admin", "GET", "/me", token, null).get("permissions"));
    assertEquals(200, roleRequest("admin", "GET", "/orders", token, null).getStatusCode().value());
    assertEquals(
        403, roleRequest("admin", "GET", "/system/staff", token, null).getStatusCode().value());
    var audit = roleOk("admin", "GET", "/system/audit-logs?actor=" + staff.s("id"), root, null);
    assertTrue(
        audit.rows("items").stream()
            .anyMatch(
                row ->
                    row.s("result").equals("failed")
                        && row.s("permission").equals("system:staff:view")));
    assertFalse(json(roleOk("admin", "GET", "/system/staff", root, null)).contains(pass));
    String auditJson = json(roleOk("admin", "GET", "/system/audit-logs", root, null));
    assertFalse(auditJson.contains(pass));
    assertFalse(auditJson.contains(secret));
    roleOk(
        "admin",
        "PUT",
        "/system/roles/" + role.s("id"),
        root,
        d("name", "看板只读", "permissions", List.of("dashboard:view")));
    assertEquals(401, roleRequest("admin", "GET", "/orders", token, null).getStatusCode().value());
    assertEquals(
        403,
        roleRequest("admin", "POST", "/system/staff/ops/disable", root, d())
            .getStatusCode()
            .value());
  }

  static String fixtureOtp(String base32) throws Exception {
    StringBuilder bits = new StringBuilder();
    for (char c : base32.toCharArray())
      bits.append(
          String.format(
                  "%5s", Integer.toBinaryString("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567".indexOf(c)))
              .replace(' ', '0'));
    byte[] bytes = new byte[bits.length() / 8];
    for (int i = 0; i < bytes.length; i++)
      bytes[i] = (byte) Integer.parseInt(bits.substring(i * 8, i * 8 + 8), 2);
    var mac = javax.crypto.Mac.getInstance("HmacSHA1");
    mac.init(new javax.crypto.spec.SecretKeySpec(bytes, "HmacSHA1"));
    var digest =
        mac.doFinal(
            java.nio.ByteBuffer.allocate(8).putLong(Instant.now().getEpochSecond() / 30).array());
    int digits =
        java.nio.ByteBuffer.wrap(digest, digest[digest.length - 1] & 15, 4).getInt() & 0x7fffffff;
    return String.format(Locale.ROOT, "%06d", digits % 1000000);
  }

  @Autowired AdminOrders adminOrders;

  @Test
  void pagedIndexMatchesSourceAtSubmillisecondDateBoundaries() {
    String buyer = "precision-buyer", shop = "precision-shop";
    Instant base = Instant.parse("2025-03-07T11:22:33.700Z");
    for (var pair : Map.of("z-first", 1, "a-second", 2, "b-third", 3).entrySet()) {
      String no = pair.getKey();
      db.put(
          "order",
          buyer,
          no,
          d(
              "order_no",
              no,
              "shop",
              d("id", shop, "name", shop),
              "created_at",
              base.plusNanos(pair.getValue()).toString(),
              "status",
              "paid",
              "pay_cents",
              103));
      String event =
          db.sql.queryForObject(
              "select event_id from order_outbox where order_no=? and delivery_state='pending'",
              String.class,
              no);
      assertTrue(orderProjection.deliver(event));
    }
    var sameMoment = adminOrders.indexed(1, 1, "", shop, "", base.plusNanos(2), base.plusNanos(2));
    assertEquals(1, sameMoment.n("total"));
    assertEquals("a-second", sameMoment.rows("items").getFirst().s("order_no"));
    var all = adminOrders.indexed(1, 3, "", shop, "", base, base.plusMillis(1));
    assertEquals(
        List.of("b-third", "a-second", "z-first"),
        all.rows("items").stream().map(row -> row.s("order_no")).toList());
    assertEquals(
        "a-second",
        adminOrders
            .indexed(2, 1, "", shop, "", base, base.plusMillis(1))
            .rows("items")
            .getFirst()
            .s("order_no"));
    db.sql.update("update order_search set created_subms=null where shop_id=?", shop);
    OrderProjection.restoreTimestampPrecision(db);
    assertEquals(
        sameMoment, adminOrders.indexed(1, 1, "", shop, "", base.plusNanos(2), base.plusNanos(2)));
  }

  @Autowired OrderProjection orderProjection;

  @Test
  void outboxReplaysOnceAfterFailureAndSearchFallsBackWhileBehind() {
    String admin = auth.token("admin", "ops").s("access_token"),
        buyer = "projection-buyer",
        no = "projection-" + id();
    // 事务回滚同时撤回源订单和索引投递。
    var snapshot =
        d(
            "order_no",
            no,
            "shop",
            d("id", "s-voyage", "name", "合成店铺"),
            "created_at",
            now(),
            "status",
            "paid",
            "pay_cents",
            103);
    assertThrows(
        Fault.class,
        () ->
            db.write(
                () -> {
                  db.put("order", buyer, no, snapshot);
                  throw Fault.conflict("回滚夹具");
                }));
    assertTrue(db.find("order", buyer, no).isEmpty());
    assertEquals(
        0,
        db.sql.queryForObject(
            "select count(*) from order_outbox where order_no=?", Integer.class, no));
    String delivery = OrderProjection.enqueue(db.sql, buyer, no);
    for (int attempt = 0; attempt < 3; attempt++) {
      db.sql.update("update order_outbox set due_ms=0 where event_id=?", delivery);
      assertFalse(orderProjection.deliver(delivery));
    }
    var dead =
        roleOk("admin", "GET", "/ops/mq/dead-letters", admin, null).rows("items").stream()
            .filter(l -> l.s("delivery_id").equals(delivery))
            .findFirst()
            .orElseThrow();
    assertEquals(3, dead.n("attempts"));
    // 修复源记录后，通过运营接口重放。同订单多次投递都读取最新快照。
    db.put("order", buyer, no, snapshot);
    db.put("order", buyer, no, snapshot.with("status", "shipped"));
    String query = "/orders?order_no=" + no;
    var before = roleOk("admin", "GET", query, admin, null);
    assertEquals("primary", before.s("search_source"));
    assertEquals("shipped", before.rows("items").getFirst().s("status"));
    String path = "/ops/mq/dead-letters/" + dead.s("id");
    roleOk("admin", "POST", path + "/replay", admin, d("reason", "源记录已校正"));
    assertEquals(
        409,
        roleRequest("admin", "POST", path + "/discard", admin, d("reason", "重复处理"))
            .getStatusCode()
            .value());
    for (int n = 0; n < 10 && !orderProjection.ready(); n++) orderProjection.drain();
    var after = roleOk("admin", "GET", query, admin, null);
    assertEquals("projection", after.s("search_source"));
    assertEquals(before.rows("items"), after.rows("items"));
    assertEquals(
        1,
        db.sql.queryForObject(
            "select count(*) from order_search where order_no=?", Integer.class, no));
    assertTrue(orderProjection.deliver(delivery));
    assertEquals("replayed", roleOk("admin", "GET", path, admin, null).s("status"));
    roleOk(
        "admin", "PUT", "/ops/switches/order_index", admin, d("enabled", false, "reason", "检索对照"));
    assertEquals("primary", roleOk("admin", "GET", query, admin, null).s("search_source"));
    roleOk(
        "admin", "PUT", "/ops/switches/order_index", admin, d("enabled", true, "reason", "恢复索引"));
  }

  @Test
  void categoryTemplateValidatesMerchantDraftsWithoutChangingPublishedFields() throws Exception {
    String admin = auth.token("admin", "ops").s("access_token"),
        merchant = auth.token("merchant", "s-voyage").s("access_token");
    var mid =
        roleOk("admin", "POST", "/categories", admin, d("parent_id", "c-travel", "name", "旅行收纳"));
    var leaf =
        roleOk("admin", "POST", "/categories", admin, d("parent_id", mid.s("id"), "name", "棉布袋"));
    String id = leaf.s("id"), route = "/categories/" + id + "/attributes";
    roleOk(
        "admin",
        "PUT",
        route,
        admin,
        d(
            "items",
            List.of(
                d(
                    "name",
                    "材质",
                    "input_type",
                    "select",
                    "required",
                    true,
                    "options",
                    List.of("棉布", "帆布")))));
    var suggestionTask =
        roleOk(
            "merchant",
            "POST",
            "/agent/product-drafts",
            merchant,
            d("title", "白色棉布模型样本", "category_id", id));
    var done = awaitDraft(merchant, suggestionTask.s("task_id"));
    assertEquals("succeeded", done.s("status"));
    var suggestion = done.rows("suggestions").getFirst();
    assertEquals("attribute:材质", suggestion.s("field"));
    assertEquals("棉布", suggestion.s("suggested"));
    var draft =
        d(
            "title",
            "白色收纳袋",
            "category_id",
            id,
            "images",
            List.of("travel-set"),
            "spec_dims",
            List.of(),
            "skus",
            List.of(d("spec", d(), "price_cents", 100, "stock", 3)),
            "shipping_template_id",
            "default");
    assertEquals(
        422, roleRequest("merchant", "POST", "/products", merchant, draft).getStatusCode().value());
    assertEquals(
        422,
        roleRequest(
                "merchant",
                "POST",
                "/products",
                merchant,
                draft.with("attributes", d("材质", "无效选项")))
            .getStatusCode()
            .value());
    assertEquals(
        "棉布",
        roleOk("merchant", "POST", "/products", merchant, draft.with("attributes", d("材质", "棉布")))
            .obj("attributes")
            .s("材质"));
    assertEquals(
        409,
        roleRequest(
                "admin", "POST", "/categories", admin, d("parent_id", mid.s("id"), "name", "棉布袋"))
            .getStatusCode()
            .value());
    assertEquals(
        422,
        roleRequest("admin", "POST", "/categories", admin, d("parent_id", id, "name", "四级类目"))
            .getStatusCode()
            .value());
  }

  @Test
  void flashAdmissionUsesOperationalLimitsAndAuditedRiskDecisions() {
    String admin = auth.token("admin", "ops").s("access_token"), buyer = login("13900001014");
    String user = auth.sessions.access("buyer", buyer).s("owner"),
        gate = "/flash-sales/fixture/tokens";
    String rule = "/risk/rules/flash_user_frequency", limit = "/ops/rate-limits/flash_checkout";
    var policy = d("enabled", true, "threshold", 1);
    try {
      roleOk("admin", "PUT", rule, admin, policy);
      assertEquals(404, call("POST", gate, buyer, d(), id()).getStatusCode().value());
      assertEquals(429, call("POST", gate, buyer, d(), id()).getStatusCode().value());
      var event =
          roleOk("admin", "GET", "/risk/events?type=flash_script", admin, null)
              .rows("items")
              .stream()
              .filter(e -> user.equals(e.s("subject")))
              .findFirst()
              .orElseThrow();
      var block =
          roleOk(
              "admin",
              "POST",
              "/risk/blocklist",
              admin,
              d("kind", "user", "value", user, "reason", "验收限制", "event_id", event.s("id")));
      assertEquals(403, call("POST", gate, buyer, d(), id()).getStatusCode().value());
      assertEquals(
          409,
          roleRequest(
                  "admin",
                  "POST",
                  "/risk/events/" + event.s("id") + "/dismiss",
                  admin,
                  d("reason", "状态已更新"))
              .getStatusCode()
              .value());
      roleOk("admin", "DELETE", "/risk/blocklist/" + block.s("id"), admin, null);
      roleOk("admin", "PUT", rule, admin, policy.with("enabled", false));
      roleOk("admin", "PUT", limit, admin, d("limit", 1, "reason", "验收网关阈值"));
      assertEquals("RATE_LIMITED", call("POST", gate, buyer, d(), id()).getBody().s("code"));
    } finally {
      roleOk("admin", "PUT", rule, admin, policy.with("threshold", 60));
      roleOk("admin", "PUT", limit, admin, d("limit", 120, "reason", "恢复默认"));
    }
  }

  @Test
  void merchantTeamActivationRoleChangeAndRemoval() {
    String owner = auth.token("merchant", "s-voyage").s("access_token"),
        phone = "13900001012",
        password = "LocalTeamFixture42";
    var invited =
        roleOk(
            "merchant",
            "POST",
            "/shop/staff",
            owner,
            d("phone", phone, "name", "验收店员", "role", "operator"));
    String staff = invited.s("id"), code = invited.s("activation_code");
    assertFalse(code.isBlank());
    assertFalse(json(roleOk("merchant", "GET", "/shop/staff", owner, null)).contains(code));
    var activation = d("phone", phone, "activation_code", code, "password", password);
    String endpoint = "/api/merchant/v1/auth/activation";
    assertEquals(204, http.postForEntity(endpoint, activation, Void.class).getStatusCode().value());
    assertEquals(401, http.postForEntity(endpoint, activation, Void.class).getStatusCode().value());
    var login = staffLogin(phone, password);
    String identity = login.obj("session").s("access_token");
    assertEquals("operator", login.rows("shops").getFirst().s("role"));
    assertEquals(
        403, roleRequest("merchant", "GET", "/inventory", identity, null).getStatusCode().value());
    var selected =
        roleOk("merchant", "POST", "/auth/sessions/shop", identity, d("shop_id", "s-voyage"));
    String token = selected.obj("session").s("access_token");
    assertEquals(staff, roleOk("merchant", "GET", "/me", token, null).obj("staff").s("id"));
    assertTrue(roleOk("merchant", "GET", "/inventory", token, null).n("total") > 0);
    assertEquals(
        403, roleRequest("merchant", "GET", "/orders", token, null).getStatusCode().value());
    assertEquals(
        403, roleRequest("merchant", "GET", "/shop/staff", token, null).getStatusCode().value());
    roleOk("merchant", "PUT", "/shop/staff/" + staff, owner, d("role", "service"));
    assertEquals(
        403, roleRequest("merchant", "GET", "/inventory", token, null).getStatusCode().value());
    assertEquals(
        200, roleRequest("merchant", "GET", "/orders", token, null).getStatusCode().value());
    roleOk("merchant", "DELETE", "/shop/staff/" + staff, owner, null);
    assertEquals(
        401, roleRequest("merchant", "GET", "/orders", token, null).getStatusCode().value());
    assertEquals(
        404,
        roleRequest("merchant", "POST", "/auth/sessions/shop", identity, d("shop_id", "s-voyage"))
            .getStatusCode()
            .value());
  }

  @Test
  void onboardingRequiresOwnedDocumentsAndVersionedApprovalBeforeShopAccess() throws Exception {
    String admin = auth.token("admin", "ops").s("access_token"),
        account = "fixture-merchant",
        password = "LocalMerchant123";
    roleOk(
        "admin",
        "POST",
        "/merchants/accounts",
        admin,
        d("account", account, "name", "演示商家", "password", password));
    var login = staffLogin(account, password);
    assertTrue(login.rows("shops").isEmpty());
    String applicant = login.obj("session").s("access_token");
    assertEquals(
        403, roleRequest("merchant", "GET", "/inventory", applicant, null).getStatusCode().value());
    var form =
        d(
            "entity_type",
            "company",
            "entity_name",
            "演示主体",
            "credit_code",
            "91310000AAAAAAAAAA",
            "legal_person",
            "测试甲",
            "contact_name",
            "测试乙",
            "contact_phone",
            "13900000023");
    var created = roleOk("merchant", "POST", "/onboarding/applications", applicant, form);
    String aid = created.s("id"),
        app = "/onboarding/applications/" + aid,
        review = "/merchants/applications/" + aid;
    var p = new java.io.ByteArrayOutputStream();
    javax.imageio.ImageIO.write(
        new java.awt.image.BufferedImage(2, 2, java.awt.image.BufferedImage.TYPE_INT_RGB),
        "png",
        p);
    var h = new HttpHeaders();
    h.setBearerAuth(applicant);
    h.setContentType(MediaType.IMAGE_PNG);
    h.set("Idempotency-Key", id());
    String image =
        http.exchange(
                "/api/merchant/v1/onboarding/licenses",
                HttpMethod.POST,
                new HttpEntity<>(p.toByteArray(), h),
                Doc.class)
            .getBody()
            .s("key");
    var updated =
        roleOk(
            "merchant",
            "PUT",
            app,
            applicant,
            d(
                "version",
                created.n("version"),
                "shop_name",
                "旅行试验店",
                "categories",
                List.of("c-travel"),
                "license_images",
                List.of(image)));
    var submitted =
        roleOk("merchant", "POST", app + "/submit", applicant, d("version", updated.n("version")));
    assertEquals(
        404,
        roleRequest(
                "admin",
                "GET",
                review + "/licenses/" + image + "?version=" + updated.n("version"),
                admin,
                null)
            .getStatusCode()
            .value());
    assertEquals(
        "image/png",
        roleOk(
                "admin",
                "GET",
                review + "/licenses/" + image + "?version=" + submitted.n("version"),
                admin,
                null)
            .s("content_type"));
    var decision =
        d(
            "decision",
            "approve",
            "version",
            submitted.n("version"),
            "commission_plan_id",
            "1",
            "category_ids",
            List.of("c-travel"));
    assertEquals(
        412,
        roleRequest("admin", "POST", review + "/decision", admin, decision.with("version", 1))
            .getStatusCode()
            .value());
    var approved = roleOk("admin", "POST", review + "/decision", admin, decision);
    String shop = approved.s("shop_id");
    assertEquals(shop, staffLogin(account, password).rows("shops").getFirst().s("id"));
    String scoped =
        roleOk("merchant", "POST", "/auth/sessions/shop", applicant, d("shop_id", shop))
            .obj("session")
            .s("access_token");
    assertEquals("旅行试验店", roleOk("merchant", "GET", "/me", scoped, null).obj("shop").s("name"));
    assertEquals(
        404,
        roleRequest("merchant", "POST", "/auth/sessions/shop", applicant, d("shop_id", "s-voyage"))
            .getStatusCode()
            .value());
    roleOk("admin", "POST", "/merchants/" + shop + "/freeze", admin, d("reason", "测试"));
    assertEquals(
        403, roleRequest("merchant", "GET", "/inventory", scoped, null).getStatusCode().value());
    roleOk("admin", "POST", "/merchants/" + shop + "/unfreeze", admin, d("reason", "测试恢复"));
    assertEquals(
        200, roleRequest("merchant", "GET", "/inventory", scoped, null).getStatusCode().value());
  }
}
