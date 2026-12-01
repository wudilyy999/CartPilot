package cartpilot;

import static cartpilot.Doc.*;

import java.io.*;
import java.net.URI;
import java.net.http.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import java.util.regex.Pattern;

/** 通过 HTTP 对打包后的应用执行长时间库存与订单幂等验收。每次启动使用独立数据目录。 */
public final class Endurance implements AutoCloseable {
  private final HttpClient client =
      HttpClient.newBuilder().connectTimeout(Duration.ofSeconds(5)).build();
  private final Path directory;
  private final PrintWriter samples;
  private Process service;
  private String base, token;
  private int starts, completed;
  private final String mysqlUrl = System.getenv("CARTPILOT_ENDURANCE_MYSQL_URL");
  private long maximumMillis;
  private final String phone = "13900009001", password = "Demo-" + id();
  private final String product = "P1001", sku = "P1001-S2";
  private final Instant began = Instant.now();

  private Endurance(Path directory) throws IOException {
    this.directory = directory.toAbsolutePath();
    this.samples =
        new PrintWriter(
            Files.newBufferedWriter(
                directory.resolve("rounds.csv"),
                StandardCharsets.UTF_8,
                StandardOpenOption.CREATE_NEW));
    samples.println(
        "round,at,service_start,contenders,elapsed_ms,stock_before,stock_after,trade_no");
    samples.flush();
  }

  private void start() throws Exception {
    Path log = directory.resolve("service-" + (++starts) + ".log");
    String exe = System.getProperty("os.name").startsWith("Windows") ? "java.exe" : "java";
    var command =
        new ProcessBuilder(
            Path.of(System.getProperty("java.home"), "bin", exe).toString(),
            "-Xmx256m",
            "-jar",
            "app.jar",
            "--server.port=0",
            "--server.address=127.0.0.1",
            "--spring.profiles.active=" + (mysqlUrl == null ? "endurance" : "mysql"),
            "--CARTPILOT_DEV_SMS=true",
            "--cartpilot.model.key=",
            "--cartpilot.model.name=");
    if (mysqlUrl != null) {
      if (!mysqlUrl.matches(
          "jdbc:mysql://127\\.0\\.0\\.1:[0-9]+/cartpilot_acceptance_[a-f0-9]{32}"))
        throw new IllegalArgumentException("持续验收需要本机独立验收库");
      var env = command.environment();
      env.put("CARTPILOT_DB", mysqlUrl);
      env.put("CARTPILOT_DB_USER", "cartpilot_test");
      env.put(
          "CARTPILOT_DB_PASSWORD",
          Objects.requireNonNull(env.remove("CARTPILOT_ENDURANCE_MYSQL_PASSWORD")));
    } else {
      command.environment().remove("CARTPILOT_DB");
    }
    command.directory(directory.toFile()).redirectErrorStream(true).redirectOutput(log.toFile());
    service = command.start();
    var port = Pattern.compile("Tomcat started on port (\\d+)");
    long deadline = System.nanoTime() + Duration.ofSeconds(60).toNanos();
    while (service.isAlive() && System.nanoTime() < deadline) {
      var m = port.matcher(Files.readString(log));
      if (m.find()) {
        base = "http://127.0.0.1:" + m.group(1) + "/api/buyer/v1";
        return;
      }
      Thread.sleep(200);
    }
    throw new IOException("Java 服务启动失败，见 " + log.getFileName());
  }

  private void stop() throws InterruptedException {
    if (service != null && service.isAlive()) {
      service.destroy();
      if (!service.waitFor(12, TimeUnit.SECONDS)) {
        service.destroyForcibly();
        if (!service.waitFor(6, TimeUnit.SECONDS)) throw new IllegalStateException("Java 服务仍在退出");
      }
    }
  }

  private Doc api(String path, Doc body, String key) throws Exception {
    var req = HttpRequest.newBuilder(URI.create(base + path)).timeout(Duration.ofSeconds(20));
    if (token != null) req.header("Authorization", "Bearer " + token);
    if (body != null)
      req.header("Content-Type", "application/json")
          .header("Idempotency-Key", key)
          .POST(HttpRequest.BodyPublishers.ofString(json(body)));
    else req.GET();
    var response = client.send(req.build(), HttpResponse.BodyHandlers.ofString());
    if (response.statusCode() / 100 != 2)
      throw new IllegalStateException(
          path + " HTTP " + response.statusCode() + " " + parse(response.body()).s("code"));
    return parse(response.body());
  }

  private Doc read(String path) throws Exception {
    return api(path, null, null);
  }

  private Doc post(String path, Doc body) throws Exception {
    return api(path, body, id());
  }

  private void register() throws Exception {
    var sms = post("/auth/sms-codes", d("phone", phone, "scene", "register"));
    token =
        post(
                "/auth/sessions",
                d(
                    "phone",
                    phone,
                    "scene",
                    "register",
                    "sms_code",
                    sms.s("dev_code"),
                    "password",
                    password))
            .s("access_token");
    post("/me/addresses", d("receiver", "持续验收", "region", "上海", "detail", "合成地址"));
  }

  private void login() throws Exception {
    token = null;
    token = post("/auth/sessions", d("phone", phone, "password", password)).s("access_token");
  }

  private int stock() throws Exception {
    return read("/products/" + product).rows("skus").stream()
        .filter(s -> sku.equals(s.s("id")))
        .findFirst()
        .orElseThrow()
        .n("stock");
  }

  private static void require(boolean result, String message) {
    if (!result) throw new AssertionError(message);
  }

  private void round(boolean restart) throws Exception {
    long start = System.nanoTime();
    int before = stock();
    var c =
        post(
            "/checkout/sessions",
            d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 1))));
    String key = id();
    var submit = d("checkout_session_id", c.s("id"), "version", c.s("version"));
    var trades = new HashSet<String>();
    String order = "";
    try (var threads = Executors.newVirtualThreadPerTaskExecutor()) {
      var go = new CountDownLatch(1);
      var replies = new ArrayList<Future<Doc>>();
      for (int i = 0; i < 4; i++)
        replies.add(
            threads.submit(
                () -> {
                  go.await();
                  return api("/orders", submit, key);
                }));
      go.countDown();
      for (var reply : replies) {
        var response = reply.get(30, TimeUnit.SECONDS);
        trades.add(response.s("trade_no"));
        order = response.rows("orders").getFirst().s("order_no");
      }
    }
    require(trades.size() == 1, "同键提交生成多笔交易");
    String trade = trades.iterator().next();
    require(before - 1 == stock(), "预占数量不一致");
    if (restart) {
      stop();
      start();
      login();
    }
    var receipt = read("/orders/by-request/" + key);
    require(
        "created".equals(receipt.s("status")) && trade.equals(receipt.obj("trade").s("trade_no")),
        "交易回执丢失");
    require(trade.equals(api("/orders", submit, key).s("trade_no")), "重试回执不一致");
    String cancel = id();
    for (int i = 0; i < 2; i++)
      require(
          "closed".equals(api("/orders/" + order + "/cancel", d(), cancel).s("status")), "未正确关单");
    int after = stock();
    require(before == after, "取消后库存未守恒");
    long millis = Duration.ofNanos(System.nanoTime() - start).toMillis();
    maximumMillis = Math.max(maximumMillis, millis);
    samples.printf(
        Locale.ROOT,
        "%d,%s,%d,4,%d,%d,%d,%s%n",
        ++completed,
        Instant.now(),
        starts,
        millis,
        before,
        after,
        trade);
    samples.flush();
    require(!samples.checkError(), "轮次日志写入失败");
  }

  private void status(String state, String error) throws IOException {
    var tmp = directory.resolve("status.tmp");
    var target = directory.resolve("status.json");
    Files.writeString(
        tmp,
        json(
            d(
                "state",
                state,
                "database",
                mysqlUrl == null ? "h2-file" : "mysql",
                "started_at",
                began.toString(),
                "updated_at",
                now(),
                "completed_rounds",
                completed,
                "service_starts",
                starts,
                "maximum_round_ms",
                maximumMillis,
                "error",
                error)));
    Files.move(tmp, target, StandardCopyOption.REPLACE_EXISTING, StandardCopyOption.ATOMIC_MOVE);
  }

  private void run(int minutes, int interval) throws Exception {
    long deadline = System.nanoTime() + Duration.ofMinutes(minutes).toNanos();
    status("starting", null);
    try {
      start();
      register();
      do {
        long next = System.nanoTime() + Duration.ofSeconds(interval).toNanos();
        if (completed > 0 && completed % 15 == 0) login();
        round(completed == 0 || (completed + 1) % 30 == 0);
        status("running", null);
        long delay = Math.min(next, deadline) - System.nanoTime();
        if (delay > 0) TimeUnit.NANOSECONDS.sleep(delay);
      } while (System.nanoTime() < deadline);
      status("passed", null);
    } catch (Exception | AssertionError problem) {
      status("failed", problem.toString());
      throw problem;
    }
  }

  @Override
  public void close() throws InterruptedException {
    samples.close();
    stop();
  }

  public static void main(String[] args) throws Exception {
    int minutes = Integer.parseInt(args[1]), interval = Integer.parseInt(args[2]);
    if (minutes < 1 || minutes > 1440 || interval < 5 || interval > 60)
      throw new IllegalArgumentException("验收时长 1–1440 分钟，轮次间隔 5–60 秒");
    try (var verifier = new Endurance(Path.of(args[0]))) {
      Runtime.getRuntime()
          .addShutdownHook(
              new Thread(
                  () -> {
                    try {
                      verifier.stop();
                    } catch (InterruptedException e) {
                      Thread.currentThread().interrupt();
                    }
                  }));
      verifier.run(minutes, interval);
    }
  }
}
