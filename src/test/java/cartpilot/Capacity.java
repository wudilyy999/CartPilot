package cartpilot;

import static cartpilot.Doc.*;

import com.zaxxer.hikari.HikariDataSource;
import java.io.*;
import java.lang.management.ManagementFactory;
import java.net.URI;
import java.net.http.*;
import java.nio.ByteBuffer;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import java.util.concurrent.atomic.*;
import java.util.function.*;
import java.util.regex.Pattern;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;
import org.h2.tools.Server;
import org.springframework.jdbc.core.JdbcTemplate;

/** 驱动保留在测试源码树；业务由独立 JAR 进程、真实 HTTP 和隔离数据库执行。 */
public final class Capacity implements AutoCloseable {
  static final String SHOP = "s-voyage",
      CARRIER = "CAPACITY",
      TOTP = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ";
  static final List<String> ALL =
      List.of(
          "checkout-soak",
          "checkout-retry",
          "stock-hot",
          "stock-spread",
          "flash",
          "cancel",
          "notice");
  final Path dir;
  final String prefix = "CAP" + UUID.randomUUID().toString().replace("-", "").substring(0, 12);
  final String password = "Capacity-" + id(), carrierSecret = "Carrier-" + id();
  final HttpClient http =
      HttpClient.newBuilder()
          .version(HttpClient.Version.HTTP_1_1)
          .connectTimeout(Duration.ofSeconds(5))
          .build();
  final int timeout;
  final List<Doc> stages = new ArrayList<>();
  final Map<String, Meter> meters = new ConcurrentHashMap<>();
  final AtomicInteger sampleCount = new AtomicInteger();
  final PrintWriter raw, resources, journalFile, errorsFile;
  final ScheduledExecutorService sampler = Executors.newSingleThreadScheduledExecutor();
  final ConcurrentLinkedQueue<Attempt> journal = new ConcurrentLinkedQueue<>();
  long projectionWaitMs;
  final Map<String, List<String>> auditFiles = new HashMap<>();
  int auditSequence;
  volatile String stage = "setup";
  final String mysql = System.getenv("CARTPILOT_CAPACITY_MYSQL_URL");
  final Instant began = Instant.now();
  Server h2;
  Process app;
  HikariDataSource source;
  JdbcTemplate sql;
  String base, merchant, admin;
  final List<Buyer> buyers = new ArrayList<>();
  final List<String> seededSkus = new ArrayList<>();

  record Buyer(int index, String owner, String token) {}

  record Reply(int status, String code, Doc body, long start, long end) {
    boolean ok() {
      return status >= 200 && status < 300 && code.equals("OK");
    }
  }

  record Attempt(
      Buyer buyer, String sku, String key, Doc body, Reply first, String phase, int sequence) {}

  record Purchase(Buyer buyer, String sku, String key, String trade, String order, Doc request) {}

  record Window(long start, long end, long cpu) {
    double seconds() {
      return (end - start) / 1e9;
    }
  }

  static boolean unknown(Reply reply) {
    return reply.status == 0 && Set.of("TIMEOUT", "TRANSPORT").contains(reply.code);
  }

  static boolean stockRejected(Reply reply) {
    return reply.status == 409
        && reply.code.equals("CONFLICT")
        && reply.body.s("message").equals("价格或库存已变更");
  }

  static void acceptable(Reply reply, boolean stock, boolean flash) {
    require(
        reply.ok()
            || unknown(reply)
            || (stock && stockRejected(reply))
            || (flash && reply.status == 409 && reply.code.equals("SOLD_OUT")),
        "首次请求出现非预期错误：HTTP " + reply.status + "/" + reply.code);
  }

  static final class Meter {
    final AtomicInteger active = new AtomicInteger(), peak = new AtomicInteger();
    final ConcurrentLinkedQueue<Reply> samples = new ConcurrentLinkedQueue<>();

    void enter() {
      peak.accumulateAndGet(active.incrementAndGet(), Math::max);
    }

    void leave(Reply sample) {
      // 统计只保留时间和结果码，完整业务回执由当前调用者持有。
      samples.add(new Reply(sample.status, sample.code, d(), sample.start, sample.end));
      active.decrementAndGet();
    }

    Doc report() {
      long start = samples.stream().mapToLong(Reply::start).min().orElse(0),
          end = samples.stream().mapToLong(Reply::end).max().orElse(start);
      double seconds = Math.max(.000001, (end - start) / 1e9);
      var times = samples.stream().mapToLong(r -> (r.end - r.start) / 1000).sorted().toArray();
      var codes = new TreeMap<String, Long>();
      samples.forEach(r -> codes.merge(r.status + "/" + r.code, 1L, Long::sum));
      long success = samples.stream().filter(Reply::ok).count();
      return d(
          "requests",
          times.length,
          "responses_2xx",
          success,
          "window_start_ns",
          start,
          "window_end_ns",
          end,
          "measured_seconds",
          seconds,
          "timeouts",
          samples.stream().filter(r -> r.code.equals("TIMEOUT")).count(),
          "transport_errors",
          samples.stream().filter(r -> r.code.equals("TRANSPORT")).count(),
          "service_errors",
          samples.stream().filter(r -> r.status >= 500).count(),
          "codes",
          codes,
          "client_peak_in_flight",
          peak.get(),
          "p50_ms",
          percentile(times, .50) / 1000.0,
          "p95_ms",
          percentile(times, .95) / 1000.0,
          "p99_ms",
          percentile(times, .99) / 1000.0,
          "request_rps",
          times.length / seconds,
          "success_rps",
          success / seconds);
    }
  }

  static long percentile(long[] sorted, double p) {
    return sorted.length == 0 ? 0 : sorted[(int) Math.ceil(sorted.length * p) - 1];
  }

  static void require(boolean condition, String message) {
    if (!condition) throw new AssertionError(message);
  }

  Capacity(Path dir, int timeout) throws IOException {
    this.dir = dir.toAbsolutePath();
    this.timeout = timeout;
    Files.createDirectories(dir);
    raw =
        new PrintWriter(
            Files.newBufferedWriter(
                dir.resolve("requests.csv"),
                StandardCharsets.UTF_8,
                StandardOpenOption.CREATE_NEW));
    raw.println("stage,phase,buyer,sequence,attempt,start_ns,end_ns,http_status,code,reference");
    resources =
        new PrintWriter(
            Files.newBufferedWriter(
                dir.resolve("resources.csv"),
                StandardCharsets.UTF_8,
                StandardOpenOption.CREATE_NEW));
    resources.println(
        "at,stage,app_cpu_ns,driver_heap_used_bytes,host_available_memory_bytes,client_in_flight");
    journalFile =
        new PrintWriter(
            Files.newBufferedWriter(
                dir.resolve("order-requests.jsonl"),
                StandardCharsets.UTF_8,
                StandardOpenOption.CREATE_NEW));
    errorsFile =
        new PrintWriter(
            Files.newBufferedWriter(
                dir.resolve("errors.jsonl"),
                StandardCharsets.UTF_8,
                StandardOpenOption.CREATE_NEW));
  }

  void start() throws Exception {
    String url, user, pass;
    if (mysql != null) {
      if (!mysql.matches("jdbc:mysql://127\\.0\\.0\\.1:[0-9]+/cartpilot_acceptance_[a-f0-9]{32}"))
        throw new IllegalArgumentException("仅允许本机独立验收库");
      url = mysql;
      user = "cartpilot_test";
      pass = Objects.requireNonNull(System.getenv("CARTPILOT_CAPACITY_MYSQL_PASSWORD"));
    } else {
      h2 =
          Server.createTcpServer(
                  "-tcpPort", "0", "-tcpDaemon", "-ifNotExists", "-baseDir", dir.toString())
              .start();
      url =
          "jdbc:h2:tcp://127.0.0.1:"
              + h2.getPort()
              + "/capacity;DATABASE_TO_LOWER=TRUE;WRITE_DELAY=0;LOCK_TIMEOUT=120000";
      user = "sa";
      pass = password;
    }
    source = new HikariDataSource();
    source.setJdbcUrl(url);
    source.setUsername(user);
    source.setPassword(pass);
    source.setMaximumPoolSize(3);
    sql = new JdbcTemplate(source);
    try (var c = source.getConnection();
        var result = c.getMetaData().getTables(null, null, "records", null)) {
      require(!result.next(), "压测数据库必须为空");
    }
    Path log = dir.resolve("application.log");
    String exe = System.getProperty("os.name").startsWith("Windows") ? "java.exe" : "java";
    var command =
        new ProcessBuilder(
            Path.of(System.getProperty("java.home"), "bin", exe).toString(),
            "-Xms256m",
            "-Xmx768m",
            "-Xlog:gc*:file=gc.log:time,uptime,level,tags",
            "-jar",
            "app.jar",
            "--server.address=127.0.0.1",
            "--server.port=0",
            "--spring.datasource.url=" + url,
            "--spring.profiles.active=" + (mysql == null ? "capacity" : "mysql"),
            "--cartpilot.model.key=",
            "--cartpilot.model.name=",
            "--spring.datasource.hikari.maximum-pool-size=10");
    var env = command.environment();
    env.put("CARTPILOT_DB_USER", user);
    env.put("CARTPILOT_DB_PASSWORD", pass);
    env.put("SPRING_DATASOURCE_USERNAME", user);
    env.put("SPRING_DATASOURCE_PASSWORD", pass);
    env.put("CARTPILOT_DEV_SMS", "true");
    env.put("CARTPILOT_MERCHANT_PASSWORD", password);
    env.put("CARTPILOT_ADMIN_PASSWORD", password);
    env.put("CARTPILOT_ADMIN_TOTP_SECRET", TOTP);
    env.put("CARTPILOT_CARRIER_SECRET", carrierSecret);
    // 保持默认后台轮询、风控和事务写锁；不为压测关闭业务检查。
    command.directory(dir.toFile()).redirectErrorStream(true).redirectOutput(log.toFile());
    app = command.start();
    long until = System.nanoTime() + Duration.ofSeconds(90).toNanos();
    var port = Pattern.compile("Tomcat started on port (\\d+)");
    while (app.isAlive() && System.nanoTime() < until) {
      var match = port.matcher(Files.exists(log) ? Files.readString(log) : "");
      if (match.find()) {
        base = "http://127.0.0.1:" + match.group(1);
        var ready =
            http.send(
                HttpRequest.newBuilder(URI.create(base + "/ready"))
                    .timeout(Duration.ofSeconds(5))
                    .GET()
                    .build(),
                HttpResponse.BodyHandlers.ofString());
        if (ready.statusCode() == 200) {
          sampler.scheduleWithFixedDelay(this::sampleResources, 0, 1, TimeUnit.SECONDS);
          return;
        }
      }
      Thread.sleep(200);
    }
    throw new IllegalStateException("服务未就绪，见 application.log");
  }

  Reply call(
      String phase,
      int actor,
      int sequence,
      int attempt,
      String method,
      String path,
      String token,
      Doc body,
      String key,
      int budget,
      Map<String, String> headers) {
    var meter = meters.computeIfAbsent(stage + "/" + phase, k -> new Meter());
    var request =
        HttpRequest.newBuilder(URI.create(base + path)).timeout(Duration.ofSeconds(budget));
    if (token != null) request.header("Authorization", "Bearer " + token);
    headers.forEach(request::header);
    if (body != null)
      request
          .header("Content-Type", "application/json")
          .header("Idempotency-Key", key)
          .method(method, HttpRequest.BodyPublishers.ofString(json(body)));
    else request.method(method, HttpRequest.BodyPublishers.noBody());
    long start;
    synchronized (meter) {
      start = System.nanoTime();
      meter.enter();
    }
    int status = 0;
    String code = "";
    Doc result = d();
    try {
      var response = http.send(request.build(), HttpResponse.BodyHandlers.ofString());
      status = response.statusCode();
      if (!response.body().isBlank()) result = parse(response.body());
      code =
          status / 100 == 2 ? "OK" : result.s("code").isBlank() ? "HTTP_ERROR" : result.s("code");
    } catch (HttpTimeoutException e) {
      code = "TIMEOUT";
    } catch (IOException e) {
      code = "TRANSPORT";
    } catch (InterruptedException e) {
      Thread.currentThread().interrupt();
      code = "INTERRUPTED";
    } catch (RuntimeException e) {
      code = "INVALID_RESPONSE";
    }
    Reply reply;
    synchronized (meter) {
      reply = new Reply(status, code, result, start, System.nanoTime());
      meter.leave(reply);
    }
    String reference = result.s("trade_no");
    if (reference.isBlank()) reference = result.s("event_key");
    synchronized (raw) {
      raw.printf(
          Locale.ROOT,
          "%s,%s,%d,%d,%d,%d,%d,%d,%s,%s%n",
          stage,
          phase,
          actor,
          sequence,
          attempt,
          start,
          reply.end,
          status,
          code,
          reference);
    }
    if (!reply.ok())
      synchronized (errorsFile) {
        errorsFile.println(
            json(
                d(
                    "stage",
                    stage,
                    "phase",
                    phase,
                    "buyer",
                    actor,
                    "sequence",
                    sequence,
                    "attempt",
                    attempt,
                    "http_status",
                    status,
                    "code",
                    code,
                    "message",
                    result.s("message"),
                    "request_key",
                    key)));
        errorsFile.flush();
        require(!errorsFile.checkError(), "错误原件写入失败");
      }
    sampleCount.incrementAndGet();
    return reply;
  }

  Reply buyer(
      Buyer b,
      String phase,
      int seq,
      int attempt,
      String method,
      String path,
      Doc body,
      String key,
      int budget) {
    return call(
        phase,
        b.index,
        seq,
        attempt,
        method,
        "/api/buyer/v1" + path,
        b.token,
        body,
        key,
        budget,
        Map.of());
  }

  Doc must(Reply r) {
    require(r.ok(), "HTTP " + r.status + " " + r.code + " in " + stage);
    return r.body;
  }

  Doc setup(Buyer b, String method, String path, Doc body) {
    return must(buyer(b, "setup", 0, 1, method, path, body, id(), 120));
  }

  Doc admin(String method, String path, Doc body) {
    return must(
        call("setup", -1, 0, 1, method, "/api/admin/v1" + path, admin, body, id(), 120, Map.of()));
  }

  Doc merchant(String method, String path, Doc body) {
    return must(
        call(
            "setup",
            -2,
            0,
            1,
            method,
            "/api/merchant/v1" + path,
            merchant,
            body,
            id(),
            120,
            Map.of()));
  }

  <T> List<T> wave(int n, IntFunction<T> operation) throws Exception {
    if (n == 0) return List.of();
    try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
      var ready = new CountDownLatch(n);
      var gate = new CountDownLatch(1);
      var tasks = new ArrayList<Future<T>>();
      for (int i = 0; i < n; i++) {
        final int index = i;
        tasks.add(
            pool.submit(
                () -> {
                  ready.countDown();
                  gate.await();
                  return operation.apply(index);
                }));
      }
      require(ready.await(45, TimeUnit.SECONDS), "并发客户端未全部就绪");
      gate.countDown();
      var results = new ArrayList<T>();
      for (var task : tasks) results.add(task.get(240, TimeUnit.SECONDS));
      return results;
    }
  }

  <T> List<T> bounded(int n, IntFunction<T> operation) throws Exception {
    if (n == 0) return List.of();
    var cursor = new AtomicInteger();
    var results = new ConcurrentHashMap<Integer, T>();
    wave(
        Math.min(8, n),
        ignored -> {
          for (int i; (i = cursor.getAndIncrement()) < n; ) results.put(i, operation.apply(i));
          return true;
        });
    var ordered = new ArrayList<T>();
    for (int i = 0; i < n; i++) ordered.add(results.get(i));
    return ordered;
  }

  void seed(int count) throws Exception {
    Doc hash = Credentials.password(password);
    var rows = new ArrayList<Object[]>();
    var stocks = new ArrayList<Object[]>();
    String now = Doc.now();
    for (int i = 0; i < 3602; i++) {
      String product = prefix + "P" + i, sku = prefix + "S" + i;
      seededSkus.add(sku);
      var variant =
          d(
              "id",
              sku,
              "product_id",
              product,
              "spec",
              d(),
              "price_cents",
              2500,
              "stock",
              100000,
              "weight_g",
              1000);
      var p =
          d(
              "id",
              product,
              "title",
              "容量测试商品 " + i,
              "category_id",
              "c-travel",
              "shop_id",
              SHOP,
              "status",
              "on_sale",
              "version",
              1,
              "image",
              "/products/P1001.webp",
              "shipping_template_id",
              "default",
              "brand",
              "合成压测",
              "subtitle",
              "隔离测试",
              "skus",
              List.of(variant));
      rows.add(new Object[] {"product", "catalog", product, json(p)});
      rows.add(new Object[] {"sku", "catalog", sku, json(variant)});
      stocks.add(new Object[] {sku, 2500, 100000});
    }
    for (int i = 0; i < count; i++) {
      String owner = prefix + "B" + i, phone = String.format(Locale.ROOT, "13975%06d", i);
      var p =
          d(
              "id",
              owner,
              "nickname",
              "容量测试买家",
              "phone_masked",
              phone.substring(0, 3) + "****" + phone.substring(7),
              "member_since",
              now);
      rows.add(new Object[] {"profile", owner, owner, json(p)});
      rows.add(new Object[] {"account", "buyer", phone, json(p)});
      rows.add(new Object[] {"password", "buyer", phone, json(hash)});
      rows.add(new Object[] {"phone", owner, owner, json(d("phone", phone))});
      rows.add(
          new Object[] {
            "address",
            owner,
            "address",
            json(
                d(
                    "id",
                    "address",
                    "receiver",
                    "容量验收",
                    "phone_masked",
                    p.s("phone_masked"),
                    "region",
                    "上海",
                    "detail",
                    "合成地址",
                    "is_default",
                    true))
          });
    }
    sql.batchUpdate("insert into records(kind,owner,id,payload) values(?,?,?,?)", rows);
    sql.batchUpdate("insert into inventory(sku,price,stock) values(?,?,?)", stocks);
    buyers.addAll(
        bounded(
            count,
            i -> {
              var r =
                  must(
                      call(
                          "login",
                          i,
                          0,
                          1,
                          "POST",
                          "/api/buyer/v1/auth/sessions",
                          null,
                          d(
                              "phone",
                              String.format(Locale.ROOT, "13975%06d", i),
                              "password",
                              password),
                          id(),
                          120,
                          Map.of()));
              return new Buyer(i, prefix + "B" + i, r.s("access_token"));
            }));
    var captcha =
        must(
            call(
                "login",
                -2,
                0,
                1,
                "GET",
                "/api/merchant/v1/auth/captcha",
                null,
                null,
                id(),
                120,
                Map.of()));
    String svg =
        new String(
            Base64.getDecoder().decode(captcha.s("image").split(",", 2)[1]),
            StandardCharsets.UTF_8);
    var match = Pattern.compile(">(\\d{6})<").matcher(svg);
    require(match.find(), "验证码无效");
    merchant =
        must(call(
                "login",
                -2,
                0,
                1,
                "POST",
                "/api/merchant/v1/auth/sessions",
                null,
                d(
                    "account",
                    "merchant",
                    "password",
                    password,
                    "captcha_id",
                    captcha.s("captcha_id"),
                    "captcha_code",
                    match.group(1)),
                id(),
                120,
                Map.of()))
            .obj("session")
            .s("access_token");
    admin =
        must(call(
                "login",
                -1,
                0,
                1,
                "POST",
                "/api/admin/v1/auth/sessions",
                null,
                d("username", "admin", "password", password, "totp", otp()),
                id(),
                120,
                Map.of()))
            .s("access_token");
    var template =
        merchant(
            "POST",
            "/coupons/templates",
            d(
                "title",
                "容量测试券",
                "kind",
                "full_reduction",
                "value",
                1,
                "threshold_cents",
                2,
                "total",
                count,
                "per_user_limit",
                1,
                "valid_from",
                Instant.now().minusSeconds(60).toString(),
                "valid_to",
                Instant.now().plusSeconds(7200).toString()));
    bounded(
        count, i -> setup(buyers.get(i), "POST", "/coupons/" + template.s("id") + "/claims", d()));
    Files.writeString(
        dir.resolve("environment.json"),
        json(
            d(
                "run",
                prefix,
                "started_at",
                began.toString(),
                "source_commit",
                System.getenv("CARTPILOT_LOAD_REVISION"),
                "dirty",
                System.getenv("CARTPILOT_LOAD_DIRTY"),
                "java",
                System.getProperty("java.version"),
                "os",
                System.getProperty("os.name"),
                "processors",
                Runtime.getRuntime().availableProcessors(),
                "database",
                mysql == null ? "H2 file over loopback TCP" : "MySQL",
                "database_version",
                databaseVersion(),
                "app_heap_max_mb",
                768,
                "host_memory_bytes",
                ((com.sun.management.OperatingSystemMXBean)
                        ManagementFactory.getOperatingSystemMXBean())
                    .getTotalMemorySize(),
                "fixture_products",
                3602,
                "fixture_buyers",
                count,
                "process_pid",
                app.pid(),
                "request_timeout_seconds",
                timeout,
                "hikari_pool_size",
                10,
                "backend_separate_process",
                true,
                "guard",
                "database write_guard row",
                "http_version",
                "HTTP/1.1")));
  }

  static String otp() throws Exception {
    Mac mac = Mac.getInstance("HmacSHA1");
    mac.init(
        new SecretKeySpec("12345678901234567890".getBytes(StandardCharsets.US_ASCII), "HmacSHA1"));
    byte[] digest =
        mac.doFinal(ByteBuffer.allocate(8).putLong(Instant.now().getEpochSecond() / 30).array());
    return String.format(
        Locale.ROOT,
        "%06d",
        (ByteBuffer.wrap(digest, digest[digest.length - 1] & 15, 4).getInt() & 0x7fffffff)
            % 1000000);
  }

  int stock(String sku) {
    return sql.queryForObject("select stock from inventory where sku=?", Integer.class, sku);
  }

  List<Doc> records(String kind) {
    return sql.query(
        "select payload from records where kind=?", (r, i) -> parse(r.getString(1)), kind);
  }

  List<Doc> selectedRecords(String kind, Set<String> ids) {
    var result = new ArrayList<Doc>();
    var keys = new ArrayList<>(ids);
    for (int start = 0; start < keys.size(); start += 256) {
      var batch = keys.subList(start, Math.min(keys.size(), start + 256));
      var parameters = new ArrayList<Object>();
      parameters.add(kind);
      parameters.addAll(batch);
      result.addAll(
          sql.query(
              "select payload from records where kind=? and id in ("
                  + String.join(",", Collections.nCopies(batch.size(), "?"))
                  + ")",
              (r, i) -> parse(r.getString(1)),
              parameters.toArray()));
    }
    return result;
  }

  Doc one(String kind, String owner, String key) {
    return sql.queryForObject(
        "select payload from records where kind=? and owner=? and id=?",
        (r, i) -> parse(r.getString(1)),
        kind,
        owner,
        key);
  }

  Doc prepare(Buyer b, String sku) {
    return setup(
        b,
        "POST",
        "/checkout/sessions",
        d("source", "buy_now", "items", List.of(d("sku_id", sku, "quantity", 1))));
  }

  Doc request(Doc c) {
    return d("checkout_session_id", c.s("id"), "version", c.s("version"));
  }

  Attempt order(Buyer b, String sku, Doc request, String key, String phase, int seq, int attempt) {
    synchronized (journalFile) {
      journalFile.println(
          json(d("stage", stage, "buyer", b.index, "key", key, "sku", sku, "request", request)));
      journalFile.flush();
      require(!journalFile.checkError(), "订单请求日志写入失败");
    }
    var result =
        new Attempt(
            b,
            sku,
            key,
            request,
            buyer(
                b,
                phase,
                seq,
                attempt,
                "POST",
                "/orders",
                request,
                key,
                phase.equals("setup-order") ? 120 : timeout),
            phase,
            seq);
    journal.add(result);
    return result;
  }

  List<Purchase> reconcile(List<Attempt> attempts, boolean exhausted) throws Exception {
    var unique = new LinkedHashMap<String, Attempt>();
    for (var a : attempts) {
      acceptable(a.first, exhausted, false);
      unique.putIfAbsent(a.key, a);
    }
    var list = new ArrayList<>(unique.values());
    var purchases =
        bounded(
            list.size(),
            i -> {
              var a = list.get(i);
              var found =
                  must(
                      buyer(
                          a.buyer,
                          "audit",
                          a.sequence,
                          1,
                          "GET",
                          "/orders/by-request/" + a.key,
                          null,
                          id(),
                          120));
              if (!found.s("status").equals("created")) {
                if (stockRejected(a.first) && exhausted) return Optional.<Purchase>empty();
                require(unknown(a.first), "明确成功的订单缺少主库回执");
                var retry =
                    buyer(
                        a.buyer, "recovery", a.sequence, 2, "POST", "/orders", a.body, a.key, 120);
                if (!retry.ok()) {
                  require(
                      exhausted && stockRejected(retry),
                      "订单未恢复：" + retry.code + " " + retry.body.s("message"));
                  return Optional.<Purchase>empty();
                }
                found =
                    must(
                        buyer(
                            a.buyer,
                            "audit",
                            a.sequence,
                            2,
                            "GET",
                            "/orders/by-request/" + a.key,
                            null,
                            id(),
                            120));
              }
              var receipt = found.obj("trade");
              require(!receipt.s("trade_no").isBlank(), "成功回执缺少交易号");
              if (a.first.ok())
                require(a.first.body.s("trade_no").equals(receipt.s("trade_no")), "回执交易号变更");
              return Optional.of(
                  new Purchase(
                      a.buyer,
                      a.sku,
                      a.key,
                      receipt.s("trade_no"),
                      receipt.rows("orders").getFirst().s("order_no"),
                      a.body));
            });
    var result = purchases.stream().flatMap(Optional::stream).toList();
    require(result.stream().map(Purchase::trade).distinct().count() == result.size(), "不同键复用了交易号");
    var keys = unique.keySet();
    long actual =
        selectedRecords("receipt", keys).stream().filter(r -> r.s("route").equals("order")).count();
    require(actual == result.size(), "主库回执数量不符");
    for (var a : attempts)
      if (a.first.ok())
        require(
            result.stream()
                .anyMatch(p -> p.key.equals(a.key) && p.trade.equals(a.first.body.s("trade_no"))),
            "重复提交返回另一交易");
    auditOrders(result, "pending_payment");
    return result;
  }

  void auditOrders(List<Purchase> purchases, String expected) throws IOException {
    var trades = new HashMap<String, Doc>();
    selectedRecords("trade", new HashSet<>(purchases.stream().map(Purchase::trade).toList()))
        .forEach(r -> trades.put(r.s("trade_no"), r));
    var orders = new HashMap<String, Doc>();
    selectedRecords("order", new HashSet<>(purchases.stream().map(Purchase::order).toList()))
        .forEach(r -> orders.put(r.s("order_no"), r));
    var ledger = new HashMap<String, List<Doc>>();
    var ledgerIds = new HashSet<String>();
    for (var p : purchases)
      for (String type : List.of("reserve", "release", "paid")) ledgerIds.add(type + "/" + p.trade);
    selectedRecords("stock-ledger", ledgerIds)
        .forEach(r -> ledger.computeIfAbsent(r.s("biz_no"), k -> new ArrayList<>()).add(r));
    var rows = new ArrayList<String>();
    rows.add(
        "trade,order,sku,state,line_quantity,reserve_entries,release_entries,paid_entries,flash");
    for (var p : purchases) {
      var t = trades.get(p.trade);
      var o = orders.get(p.order);
      require(t != null && o != null, "主库缺交易或订单");
      require(t.s("status").equals(expected) && o.s("status").equals(expected), "主库状态不符");
      require(
          o.s("trade_no").equals(p.trade)
              && o.rows("lines").size() == 1
              && o.rows("lines").getFirst().s("sku_id").equals(p.sku),
          "订单行不符");
      var lines = ledger.getOrDefault(p.trade, List.of());
      long reserve = lines.stream().filter(r -> r.s("biz_type").equals("reserve")).count(),
          release = lines.stream().filter(r -> r.s("biz_type").equals("release")).count(),
          paid = lines.stream().filter(r -> r.s("biz_type").equals("paid")).count();
      if (!o.rows("lines").getFirst().containsKey("flash_item")) {
        require(
            reserve == 1 && release == (expected.equals("closed") ? 1 : 0) && paid == 0, "流水次数不符");
        for (var r : lines) {
          if (r.s("biz_type").equals("reserve"))
            require(r.n("delta_available") == -1 && r.n("delta_reserved") == 1, "预占流水不符");
          if (r.s("biz_type").equals("release"))
            require(r.n("delta_available") == 1 && r.n("delta_reserved") == -1, "释放流水不符");
        }
      }
      rows.add(
          p.trade
              + ","
              + p.order
              + ","
              + p.sku
              + ","
              + expected
              + ",1,"
              + reserve
              + ","
              + release
              + ","
              + paid
              + ","
              + o.rows("lines").getFirst().containsKey("flash_item"));
    }
    String file = stage + "-" + expected + "-" + (++auditSequence) + "-audit.csv";
    Files.write(dir.resolve(file), rows);
    auditFiles.computeIfAbsent(stage, ignored -> new ArrayList<>()).add(file);
  }

  Window closeOrders(List<Purchase> purchases, boolean timed) throws Exception {
    IntFunction<Reply> cancel =
        i -> {
          var p = purchases.get(i);
          return buyer(
              p.buyer,
              timed ? "cancel" : "cleanup",
              i,
              1,
              "POST",
              "/orders/" + p.order + "/cancel",
              d(),
              "close-" + p.key,
              timed ? timeout : 120);
        };
    long start = System.nanoTime(), cpu = cpuNanos();
    var results = timed ? wave(purchases.size(), cancel) : bounded(purchases.size(), cancel);
    var window = new Window(start, System.nanoTime(), cpuNanos() - cpu);
    results.forEach(r -> acceptable(r, false, false));
    bounded(
        purchases.size(),
        i -> {
          var p = purchases.get(i);
          var first = results.get(i);
          if (first.ok()) require(first.body.s("status").equals("closed"), "取消结果不符");
          var replay =
              must(
                  buyer(
                      p.buyer,
                      "cancel-replay",
                      i,
                      2,
                      "POST",
                      "/orders/" + p.order + "/cancel",
                      d(),
                      "close-" + p.key,
                      120));
          require(replay.s("status").equals("closed"), "重复取消不符");
          var state =
              must(
                  buyer(
                      p.buyer,
                      "audit",
                      i,
                      1,
                      "GET",
                      "/trades/" + p.trade + "/payment-status",
                      null,
                      id(),
                      120));
          require(state.s("status").equals("closed"), "支付状态未关闭");
          return true;
        });
    auditOrders(purchases, "closed");
    var trades = new HashSet<>(purchases.stream().map(Purchase::trade).toList());
    require(
        records("payment").stream().noneMatch(r -> trades.contains(r.s("trade_no"))),
        "未付款订单产生支付流水");
    require(
        sql
            .queryForList(
                "select ref_no from commerce_deadline where task_kind='pay'", String.class)
            .stream()
            .noneMatch(trades::contains),
        "残留到期任务");
    require(
        records("coupon").stream()
            .noneMatch(r -> r.s("status").equals("locked") && trades.contains(r.s("trade_no"))),
        "优惠券未释放");
    int pending =
        sql.queryForObject(
            "select count(*) from order_outbox where delivery_state not in ('done','resolved')",
            Integer.class);
    projectionWaitMs =
        waitProjection(
            new HashSet<>(purchases.stream().map(Purchase::order).toList()),
            Math.min(1800, Math.max(120, pending / 25 + 30)));
    auditProjection(purchases, "closed");
    require(
        records("payment-posting").stream().noneMatch(r -> trades.contains(r.s("trade_no"))),
        "未付款订单产生支付记账");
    return window;
  }

  void auditProjection(List<Purchase> purchases, String expected) {
    var projections = new HashMap<String, Doc>();
    var orderIds = purchases.stream().map(Purchase::order).toList();
    for (int startIndex = 0; startIndex < orderIds.size(); startIndex += 256) {
      var batch = orderIds.subList(startIndex, Math.min(orderIds.size(), startIndex + 256));
      sql.query(
          "select order_no,buyer_id,summary_json from order_search where order_no in ("
              + String.join(",", Collections.nCopies(batch.size(), "?"))
              + ")",
          (org.springframework.jdbc.core.RowCallbackHandler)
              r ->
                  projections.put(
                      r.getString(1), d("buyer", r.getString(2), "summary", parse(r.getString(3)))),
          batch.toArray());
    }
    for (var p : purchases) {
      var view = projections.get(p.order);
      require(
          view != null
              && view.s("buyer").equals(p.buyer.owner)
              && view.obj("summary").s("status").equals(expected),
          "订单投影与主库状态或归属不符");
    }
  }

  long waitProjection(Set<String> orders, int seconds) throws Exception {
    long started = System.nanoTime();
    long until = System.nanoTime() + Duration.ofSeconds(seconds).toNanos();
    while (System.nanoTime() < until) {
      var pending =
          sql.queryForList(
              "select order_no from order_outbox where delivery_state not in ('done','resolved')",
              String.class);
      if (pending.stream().noneMatch(orders::contains))
        return (System.nanoTime() - started) / 1000000;
      Thread.sleep(200);
    }
    throw new AssertionError("订单投影未追平");
  }

  void recordStage(int offered, Window window, Doc audit) throws IOException {
    var phases = d();
    String group = stage + "/";
    meters.forEach(
        (key, meter) -> {
          if (key.startsWith(group)) phases.put(key.substring(group.length()), meter.report());
        });
    var result =
        d(
            "scenario",
            stage,
            "offered_concurrency",
            offered,
            "measurement_start_ns",
            window.start,
            "measurement_end_ns",
            window.end,
            "measured_seconds",
            window.seconds(),
            "measurement_app_cpu_ms",
            Math.max(0, window.cpu) / 1000000,
            "projection_wait_ms",
            projectionWaitMs,
            "phases",
            phases,
            "audit",
            audit.with("order_audit_files", auditFiles.getOrDefault(stage, List.of())),
            "completed_at",
            Doc.now());
    stages.add(result);
    raw.flush();
    require(!raw.checkError(), "请求原件写入失败");
    Files.writeString(dir.resolve("summary.json"), json(d("run", prefix, "stages", stages)));
    System.out.println("CAPACITY " + json(result));
    meters.keySet().removeIf(key -> key.startsWith(group));
    journal.clear();
  }

  String databaseVersion() throws Exception {
    try (var c = source.getConnection()) {
      return c.getMetaData().getDatabaseProductVersion();
    }
  }

  void sampleResources() {
    var runtime = Runtime.getRuntime();
    var system =
        (com.sun.management.OperatingSystemMXBean) ManagementFactory.getOperatingSystemMXBean();
    resources.printf(
        Locale.ROOT,
        "%s,%s,%d,%d,%d,%d%n",
        Doc.now(),
        stage,
        cpuNanos(),
        runtime.totalMemory() - runtime.freeMemory(),
        system.getFreeMemorySize(),
        meters.values().stream().mapToInt(m -> m.active.get()).sum());
    resources.flush();
  }

  long cpuNanos() {
    return app.info().totalCpuDuration().orElse(Duration.ZERO).toNanos();
  }

  void burstOrders(int n, String kind) throws Exception {
    stage = kind + "-" + n;
    String hot = seededSkus.get(0);
    int old = stock(hot), available = kind.equals("stock-hot") ? n * 3 / 5 : n;
    if (kind.equals("stock-hot"))
      sql.update("update inventory set stock=? where sku=?", available, hot);
    var checks =
        bounded(
            n,
            i ->
                prepare(
                    buyers.get(i), kind.equals("stock-spread") ? seededSkus.get(100 + i) : hot));
    var keys = new ArrayList<String>();
    for (int i = 0; i < n; i++) keys.add(stage + "-" + i);
    long cpu = cpuNanos(), start = System.nanoTime();
    int count = kind.equals("checkout-retry") ? n * 2 : n;
    var replies =
        wave(
            count,
            i -> {
              int index = i % n;
              String sku = kind.equals("stock-spread") ? seededSkus.get(100 + index) : hot;
              return order(
                  buyers.get(index),
                  sku,
                  request(checks.get(index)),
                  keys.get(index),
                  "submit",
                  index,
                  i / n + 1);
            });
    var window = new Window(start, System.nanoTime(), cpuNanos() - cpu);
    var purchases = reconcile(replies, kind.equals("stock-hot"));
    require(purchases.size() == available, "成功交易数不符");
    if (kind.equals("stock-hot")) require(stock(hot) == 0, "热点库存扣减不符");
    else if (!kind.equals("stock-spread")) require(stock(hot) == old - n, "同键重复扣库存");
    else for (int i = 0; i < n; i++) require(stock(seededSkus.get(100 + i)) == 99999, "分散库存扣减不符");
    // 丢弃一份成功回执，再按原请求重试并核对主库。
    if (!purchases.isEmpty()) {
      var p = purchases.getFirst();
      var again =
          must(
              buyer(
                  p.buyer, "receipt-loss-replay", 0, 3, "POST", "/orders", p.request, p.key, 120));
      require(again.s("trade_no").equals(p.trade), "丢回执后重复建单");
    }
    closeOrders(purchases, false);
    if (kind.equals("stock-hot")) {
      require(stock(hot) == available, "热点库存未恢复");
      sql.update("update inventory set stock=? where sku=?", old, hot);
    } else if (kind.equals("stock-spread"))
      for (int i = 0; i < n; i++) require(stock(seededSkus.get(100 + i)) == 100000, "分散库存未恢复");
    else require(stock(hot) == old, "重复提交库存未恢复");
    recordStage(
        n,
        window,
        d(
            "unique_trades",
            purchases.size(),
            "expected_trades",
            available,
            "closed_trades",
            purchases.size(),
            "stock_restored",
            true,
            "distinct_request_keys",
            n,
            "offered_requests",
            count));
  }

  void soak(int n, int seconds) throws Exception {
    stage = "checkout-soak-" + n;
    var attempts = new ConcurrentLinkedQueue<Attempt>();
    var errors = new ConcurrentLinkedQueue<Reply>();
    var warm =
        bounded(
            Math.min(n, 10),
            i -> {
              var b = buyers.get(i);
              String sku = seededSkus.get(1200 + i);
              var c = prepare(b, sku);
              return order(b, sku, request(c), stage + "-warm-" + i, "warmup", 0, 1);
            });
    closeOrders(reconcile(warm, false), false);
    var ready = new CountDownLatch(n);
    var gate = new CountDownLatch(1);
    var until = new AtomicLong();
    long cpu = cpuNanos(), started;
    try (var pool = Executors.newVirtualThreadPerTaskExecutor()) {
      var tasks = new ArrayList<Future<?>>();
      for (int i = 0; i < n; i++) {
        final int index = i;
        tasks.add(
            pool.submit(
                () -> {
                  ready.countDown();
                  gate.await();
                  var b = buyers.get(index);
                  String sku = seededSkus.get(1200 + index);
                  for (int seq = 0; System.nanoTime() < until.get(); seq++) {
                    String key = stage + "-" + index + "-" + seq;
                    var prepared =
                        buyer(
                            b,
                            "prepare",
                            seq,
                            1,
                            "POST",
                            "/checkout/sessions",
                            d(
                                "source",
                                "buy_now",
                                "items",
                                List.of(d("sku_id", sku, "quantity", 1))),
                            "prepare-" + key,
                            timeout);
                    if (prepared.ok()) {
                      var submitted = order(b, sku, request(prepared.body), key, "submit", seq, 1);
                      attempts.add(submitted);
                      acceptable(submitted.first, false, false);
                      if (unknown(submitted.first) && !resolveDuringLoad(submitted, until.get()))
                        break;
                    } else errors.add(prepared);
                  }
                  return null;
                }));
      }
      require(ready.await(45, TimeUnit.SECONDS), "持续买家未就绪");
      started = System.nanoTime();
      until.set(started + Duration.ofSeconds(seconds).toNanos());
      gate.countDown();
      for (var task : tasks) task.get(seconds + 180, TimeUnit.SECONDS);
    }
    var window = new Window(started, System.nanoTime(), cpuNanos() - cpu);
    errors.forEach(r -> acceptable(r, false, false));
    var purchases = reconcile(new ArrayList<>(attempts), false);
    require(!purchases.isEmpty(), "持续负载没有实际成单");
    closeOrders(purchases, false);
    for (int i = 0; i < n; i++) require(stock(seededSkus.get(1200 + i)) == 100000, "持续下单库存未恢复");
    recordStage(
        n,
        window,
        d(
            "target_seconds",
            seconds,
            "load_window_seconds",
            seconds,
            "tail_drain_seconds",
            Math.max(0, window.seconds() - seconds),
            "first_orders",
            attempts.stream().filter(a -> a.first.ok()).count(),
            "audited_trades",
            purchases.size(),
            "prepare_failures",
            errors.size(),
            "stock_restored",
            true,
            "unresolved_orders",
            0));
  }

  /** 一位买家的上一笔结果未明时保持同一意图，避免新订单抢先锁定旧报价选中的券。 */
  boolean resolveDuringLoad(Attempt a, long deadline) {
    for (int retry = 2; System.nanoTime() < deadline; retry++) {
      var lookup =
          buyer(
              a.buyer,
              "load-lookup",
              a.sequence,
              retry,
              "GET",
              "/orders/by-request/" + a.key,
              null,
              id(),
              timeout);
      acceptable(lookup, false, false);
      if (lookup.ok() && lookup.body.s("status").equals("created")) return true;
      if (System.nanoTime() >= deadline) return false;
      var replay =
          buyer(
              a.buyer,
              "load-recovery",
              a.sequence,
              retry,
              "POST",
              "/orders",
              a.body,
              a.key,
              timeout);
      acceptable(replay, false, false);
      if (replay.ok()) return true;
    }
    return false;
  }

  List<Purchase> pending(int n, String label) throws Exception {
    var rows =
        bounded(
            n,
            i -> {
              var b = buyers.get(i);
              String sku = seededSkus.get(2300 + i);
              var c = prepare(b, sku);
              return order(b, sku, request(c), label + "-" + i, "setup-order", i, 1);
            });
    return reconcile(rows, false);
  }

  Map<String, String> couponStates(int n) {
    var owners = new HashSet<>(buyers.subList(0, n).stream().map(Buyer::owner).toList());
    var states = new TreeMap<String, String>();
    sql.query(
        "select owner,id,payload from records where kind='coupon'",
        (org.springframework.jdbc.core.RowCallbackHandler)
            r -> {
              if (owners.contains(r.getString(1)))
                states.put(r.getString(2), parse(r.getString(3)).s("status"));
            });
    return states;
  }

  void cancel(int n) throws Exception {
    stage = "cancel-" + n;
    var stocks = new ArrayList<Integer>();
    for (int i = 0; i < n; i++) stocks.add(stock(seededSkus.get(2300 + i)));
    var couponBaseline = couponStates(n);
    Set<String> before =
        records("message").stream()
            .filter(m -> m.s("type").equals("assistant"))
            .map(m -> m.s("id"))
            .collect(java.util.stream.Collectors.toSet());
    var orders = pending(n, stage);
    var window = closeOrders(orders, true);
    for (int i = 0; i < n; i++)
      require(stock(seededSkus.get(2300 + i)) == stocks.get(i), "千笔关单库存未恢复");
    require(couponBaseline.equals(couponStates(n)), "关单后券状态偏离本场基线");
    require(
        records("message").stream()
            .filter(m -> m.s("type").equals("assistant"))
            .allMatch(m -> before.contains(m.s("id"))),
        "未发货关单误发提醒");
    recordStage(
        n,
        window,
        d(
            "orders",
            n,
            "distinct_buyers",
            orders.stream().map(p -> p.buyer.owner).distinct().count(),
            "closed_trades",
            orders.size(),
            "stock_restored",
            true,
            "residual_deadlines",
            0,
            "false_notices",
            0));
  }

  void flash(int n) throws Exception {
    stage = "flash-" + n;
    String sku = seededSkus.get(10);
    int original = stock(sku), quantity = n * 3 / 5;
    Instant now = Instant.now();
    var session =
        admin(
            "POST",
            "/flash-sales/sessions",
            d(
                "title",
                "容量测试秒杀",
                "register_deadline",
                now.plusSeconds(10).toString(),
                "starts_at",
                now.plusSeconds(15).toString(),
                "ends_at",
                now.plusSeconds(1200).toString()));
    var item =
        merchant(
            "POST",
            "/flash-sales/sessions/" + session.s("id") + "/registrations",
            d("sku_id", sku, "quantity", quantity, "per_user_limit", 1, "flash_price_cents", 1));
    admin(
        "POST",
        "/flash-sales/registrations/" + item.s("id") + "/decision",
        d("decision", "approve"));
    admin("POST", "/flash-sales/sessions/" + session.s("id") + "/warmup", d());
    require(stock(sku) == original - quantity, "活动库存预留不符");
    while (Instant.now().isBefore(now.plusSeconds(15))) Thread.sleep(100);
    var tickets =
        bounded(
            n,
            i ->
                setup(
                    buyers.get(i),
                    "POST",
                    "/flash-sales/" + item.s("id") + "/tokens",
                    d("address_id", "address")));
    long cpu = cpuNanos(), start = System.nanoTime();
    var replies =
        wave(
            n,
            i ->
                buyer(
                    buyers.get(i),
                    "submit",
                    i,
                    1,
                    "POST",
                    "/flash-sales/" + item.s("id") + "/orders",
                    tickets.get(i),
                    stage + "-" + i,
                    timeout));
    var window = new Window(start, System.nanoTime(), cpuNanos() - cpu);
    replies.forEach(r -> acceptable(r, false, true));
    var optional =
        bounded(
            n,
            i -> {
              var b = buyers.get(i);
              var again =
                  buyer(
                      b,
                      "flash-replay",
                      i,
                      2,
                      "POST",
                      "/flash-sales/" + item.s("id") + "/orders",
                      tickets.get(i),
                      stage + "-" + i,
                      120);
              if (!again.ok()) {
                require(
                    again.status == 409 && again.code.equals("SOLD_OUT"), "秒杀异常结果：" + again.code);
                return Optional.<Purchase>empty();
              }
              String no = again.body.s("trade_no");
              require(!no.isBlank(), "秒杀受理缺少交易");
              if (replies.get(i).ok())
                require(replies.get(i).body.s("trade_no").equals(no), "秒杀重复受理");
              var t = one("trade", b.owner, no);
              return Optional.of(
                  new Purchase(
                      b, sku, stage + "-" + i, no, t.rows("orders").getFirst().s("order_no"), d()));
            });
    var winners = optional.stream().flatMap(Optional::stream).toList();
    require(winners.size() == quantity, "秒杀超售或漏建单");
    var reconciled = admin("POST", "/flash-sales/activities/" + item.s("id") + "/reconcile", d());
    require(reconciled.n("remaining") == 0 && reconciled.n("pending") == quantity, "秒杀对账不符");
    require(
        !Boolean.TRUE.equals(reconciled.get("corrected"))
            && reconciled.n("previous_remaining") == 0,
        "秒杀对账修正了原始库存，保留失败");
    var winnerTrades = new HashSet<>(winners.stream().map(Purchase::trade).toList());
    require(
        records("flash-reservation").stream()
                .filter(r -> winnerTrades.contains(r.s("trade_no")))
                .count()
            == quantity,
        "秒杀预约与交易数不符");
    closeOrders(winners, false);
    require(one("flash-item", "platform", item.s("id")).n("remaining") == quantity, "取消未回补活动库存");
    require(stock(sku) == original - quantity, "秒杀重复归还普通库存");
    // 时间推进只作用于已经结束的测量和关单，用于核对活动结束回补。
    var ended =
        one("flash-session", "platform", session.s("id"))
            .with("ends_at", Instant.now().minusSeconds(1).toString());
    sql.update(
        "update records set payload=? where kind='flash-session' and owner='platform' and id=?",
        json(ended),
        session.s("id"));
    long until = System.nanoTime() + Duration.ofSeconds(45).toNanos();
    while (stock(sku) != original && System.nanoTime() < until) Thread.sleep(200);
    require(stock(sku) == original, "活动结束未归还库存");
    require(one("flash-item", "platform", item.s("id")).n("remaining") == 0, "活动结束后剩余非零");
    var finalReconcile =
        admin("POST", "/flash-sales/activities/" + item.s("id") + "/reconcile", d());
    require(!Boolean.TRUE.equals(finalReconcile.get("corrected")), "结束对账修正了活动状态，保留失败");
    var allocation = one("stock-ledger", sku, "flash_allocate/" + item.s("id"));
    var returned = one("stock-ledger", sku, "flash_end/" + item.s("id"));
    require(
        allocation.n("delta_available") == -quantity
            && allocation.n("delta_reserved") == quantity
            && returned.n("delta_available") == quantity
            && returned.n("delta_reserved") == -quantity,
        "活动预留与结束流水不守恒");
    recordStage(
        n,
        window,
        d(
            "activity_quantity",
            quantity,
            "reservations",
            winners.size(),
            "unique_trades",
            winners.stream().map(Purchase::trade).distinct().count(),
            "cancelled",
            winners.size(),
            "stock_restored",
            true,
            "end_clock_advanced_after_measurement",
            true,
            "reconciliation_corrected",
            false,
            "allocation_ledger_entries",
            1,
            "end_ledger_entries",
            1));
  }

  void notice(int n) throws Exception {
    stage = "notice-" + n;
    var stocks = new ArrayList<Integer>();
    for (int i = 0; i < n; i++) stocks.add(stock(seededSkus.get(2300 + i)));
    var orders = pending(n, stage);
    bounded(
        n,
        i -> {
          var p = orders.get(i);
          var payment =
              setup(
                  p.buyer,
                  "POST",
                  "/trades/" + p.trade + "/payments",
                  d("channel", "mockpay_wallet"));
          require(payment.s("status").equals("succeeded"), "模拟付款失败");
          merchant(
              "POST",
              "/orders/" + p.order + "/shipment",
              d("carrier", CARRIER, "waybill_no", prefix + "W" + n + "_" + i));
          return true;
        });
    var rules =
        bounded(
            n,
            i ->
                setup(
                    orders.get(i).buyer,
                    "POST",
                    "/orders/" + orders.get(i).order + "/logistics-follow",
                    d("enabled", true)));
    var events = new ArrayList<Doc>();
    for (int i = 0; i < n; i++)
      events.add(
          d(
              "event_id",
              prefix + "_" + n + "_" + i,
              "order_no",
              orders.get(i).order,
              "waybill_no",
              prefix + "W" + n + "_" + i,
              "status",
              "exception",
              "description",
              "合成运输延误",
              "occurred_at",
              Doc.now()));
    long cpu = cpuNanos(), start = System.nanoTime();
    var replies = wave(n, i -> callback("callback", i, 1, events.get(i), timeout));
    var window = new Window(start, System.nanoTime(), cpuNanos() - cpu);
    replies.forEach(r -> acceptable(r, false, false));
    var keys =
        bounded(
            n,
            i -> {
              var r = replies.get(i);
              var replay = callback("callback-replay", i, 2, events.get(i), 120);
              require(replay.ok(), "物流回调失败：" + replay.code);
              if (r.ok()) require(r.body.equals(replay.body), "重复物流回执不符");
              return replay.body.s("event_key");
            });
    long inputEnd = replies.stream().mapToLong(Reply::end).max().orElseThrow(), persisted = 0;
    var keySet = new HashSet<>(keys);
    long until = System.nanoTime() + Duration.ofSeconds(120).toNanos();
    while (System.nanoTime() < until) {
      var done =
          sql.queryForList(
              "select event_key from logistics_outbox where delivery_state='done'", String.class);
      if (done.containsAll(keys)) {
        persisted = System.nanoTime();
        break;
      }
      Thread.sleep(100);
    }
    require(persisted > 0, "物流消息未全部送达");
    var read =
        bounded(
            n,
            i -> {
              var p = orders.get(i);
              var inbox = setup(p.buyer, "GET", "/messages?type=assistant", null).rows("items");
              String mid =
                  sql.queryForObject(
                      "select message_id from logistics_outbox where event_key=?",
                      String.class,
                      keys.get(i));
              require(
                  inbox.stream()
                          .filter(
                              m ->
                                  m.s("id").equals(mid)
                                      && m.s("link").contains(rules.get(i).s("conversation_id")))
                          .count()
                      == 1,
                  "买家列表不匹配");
              var conversation =
                  setup(
                      p.buyer,
                      "GET",
                      "/agent/conversations/" + rules.get(i).s("conversation_id"),
                      null);
              require(
                  conversation.rows("messages").stream().filter(m -> m.s("id").equals(mid)).count()
                      == 1,
                  "通知未关联会话");
              return mid;
            });
    long listsVerified = System.nanoTime();
    require(read.stream().distinct().count() == n, "通知编号重复");
    bounded(n, i -> must(callback("event-replay", i, 3, events.get(i), 120)));
    Thread.sleep(1200);
    var noticeAudit = new ArrayList<String>();
    noticeAudit.add(
        "buyer,trade,order,event_key,message_id,conversation_id,trigger_count,history_entries,payment_entries,reserve_entries,paid_entries,created_ms,finished_ms");
    var payments = new HashMap<String, Integer>();
    records("payment").forEach(p -> payments.merge(p.s("trade_no"), 1, Integer::sum));
    var ledgers = new HashMap<String, List<Doc>>();
    var ledgerIds = new HashSet<String>();
    for (var p : orders)
      for (String type : List.of("reserve", "paid")) ledgerIds.add(type + "/" + p.trade);
    selectedRecords("stock-ledger", ledgerIds)
        .forEach(p -> ledgers.computeIfAbsent(p.s("biz_no"), ignored -> new ArrayList<>()).add(p));
    long[] lags = new long[n];
    for (int i = 0; i < n; i++) {
      var rule = one("reminder", orders.get(i).buyer.owner, rules.get(i).s("id"));
      require(rule.n("trigger_count") == 1 && rule.rows("history").size() == 1, "重投事件再次触发");
      var p = orders.get(i);
      require(
          rule.rows("history").getFirst().s("event_key").equals(keys.get(i))
              && rule.rows("history").getFirst().s("message_id").equals(read.get(i)),
          "触发历史指向另一事件或消息");
      var outbox =
          sql.queryForMap(
              "select buyer_id,order_no,created_ms,finished_ms from logistics_outbox where"
                  + " event_key=?",
              keys.get(i));
      require(
          p.buyer.owner.equals(outbox.get("buyer_id")) && p.order.equals(outbox.get("order_no")),
          "通知归属不匹配");
      var entries = ledgers.getOrDefault(p.trade, List.of());
      long reserve = entries.stream().filter(r -> r.s("biz_type").equals("reserve")).count(),
          paid = entries.stream().filter(r -> r.s("biz_type").equals("paid")).count();
      require(
          reserve == 1 && paid == 1 && payments.getOrDefault(p.trade, 0) == 1, "通知准备的支付或库存流水不唯一");
      require(
          entries.stream()
              .filter(r -> r.s("biz_type").equals("paid"))
              .allMatch(r -> r.n("delta_reserved") == -1 && r.n("delta_sold") == 1),
          "付款库存流水不符");
      long created = ((Number) outbox.get("created_ms")).longValue(),
          finished = ((Number) outbox.get("finished_ms")).longValue();
      require(finished >= created, "通知消费时间倒序");
      lags[i] = finished - created;
      noticeAudit.add(
          p.buyer.index
              + ","
              + p.trade
              + ","
              + p.order
              + ","
              + keys.get(i)
              + ","
              + read.get(i)
              + ","
              + rules.get(i).s("conversation_id")
              + ",1,1,1,1,1,"
              + created
              + ","
              + finished);
    }
    require(
        sql
                .queryForList(
                    "select event_key from logistics_outbox where delivery_state='done'",
                    String.class)
                .stream()
                .filter(keySet::contains)
                .count()
            == n,
        "消费记录不齐");
    for (int i = 0; i < n; i++) {
      var p = orders.get(i);
      require(stock(p.sku) == stocks.get(i) - 1, "付款后库存与本场基线不符");
      var order = one("order", p.buyer.owner, p.order);
      String eventKey = keys.get(i);
      require(
          order.s("status").equals("shipped")
              && order.obj("shipment").s("last_event_id").equals(keys.get(i)),
          "物流事实未落到正确订单");
      require(
          order.obj("shipment").rows("events").stream()
                  .filter(e -> e.s("event_id").equals(eventKey))
                  .count()
              == 1,
          "重复回调增加了轨迹事件");
    }
    Files.write(dir.resolve(stage + "-notification-audit.csv"), noticeAudit);
    Arrays.sort(lags);
    var tradeSet = new HashSet<>(orders.stream().map(Purchase::trade).toList());
    require(
        records("payment").stream().filter(p -> tradeSet.contains(p.s("trade_no"))).count() == n,
        "支付记录数不符");
    int pendingProjection =
        sql.queryForObject(
            "select count(*) from order_outbox where delivery_state not in ('done','resolved')",
            Integer.class);
    projectionWaitMs =
        waitProjection(
            new HashSet<>(orders.stream().map(Purchase::order).toList()),
            Math.min(1800, Math.max(120, pendingProjection / 25 + 30)));
    auditProjection(orders, "shipped");
    recordStage(
        n,
        window,
        d(
            "callbacks",
            n,
            "messages",
            n,
            "distinct_buyers",
            n,
            "distinct_messages",
            read.stream().distinct().count(),
            "notifications_after_replay",
            n,
            "all_persisted_after_input_upper_ms",
            Math.max(0, persisted - inputEnd) / 1000000.0,
            "all_lists_verified_after_input_upper_ms",
            Math.max(0, listsVerified - inputEnd) / 1000000.0,
            "server_delivery_p50_ms",
            percentile(lags, .50),
            "server_delivery_p95_ms",
            percentile(lags, .95),
            "server_delivery_p99_ms",
            percentile(lags, .99),
            "notification_audit_file",
            stage + "-notification-audit.csv",
            "unresolved_events",
            0));
  }

  Reply callback(String phase, int index, int attempt, Doc event, int budget) {
    String time = Long.toString(Instant.now().getEpochSecond());
    String signed =
        LogisticsEvents.signature(
            carrierSecret, time, json(event).getBytes(StandardCharsets.UTF_8));
    return call(
        phase,
        index,
        0,
        attempt,
        "POST",
        "/callbacks/logistics/" + CARRIER,
        null,
        event,
        event.s("event_id"),
        budget,
        Map.of("X-Carrier-Timestamp", time, "X-Carrier-Signature", signed));
  }

  void run(List<Integer> sizes, int seconds, List<String> scenarios) throws Exception {
    Files.writeString(
        dir.resolve("plan.json"),
        json(
            d(
                "sizes",
                sizes,
                "scenarios",
                scenarios,
                "duration_seconds",
                seconds,
                "timeout_seconds",
                timeout)));
    state("starting", null);
    try {
      start();
      seed(Collections.max(sizes));
      for (int n : sizes)
        for (String scenario : scenarios) {
          stage = scenario + "-" + n;
          projectionWaitMs = 0;
          state("running", null);
          switch (scenario) {
            case "checkout-soak" -> soak(n, seconds);
            case "checkout-retry", "stock-hot", "stock-spread" -> burstOrders(n, scenario);
            case "flash" -> flash(n);
            case "cancel" -> cancel(n);
            case "notice" -> notice(n);
            default -> throw new IllegalArgumentException("未知场景");
          }
        }
      state("passed", null);
    } catch (Exception | AssertionError e) {
      String error = e.getClass().getSimpleName() + ": " + e.getMessage();
      state("failed", error);
      raw.flush();
      var phases = d();
      meters.forEach((key, meter) -> phases.put(key, meter.report()));
      Files.writeString(dir.resolve("failure-phases.json"), json(phases));
      try {
        recoverCommitted();
      } catch (Exception | AssertionError recoveryFailure) {
        Files.writeString(
            dir.resolve("recovery.json"),
            json(
                d(
                    "state",
                    "failed",
                    "error",
                    recoveryFailure.getClass().getSimpleName()
                        + ": "
                        + recoveryFailure.getMessage())));
        e.addSuppressed(recoveryFailure);
      }
      state("failed", error);
      throw e;
    }
  }

  void recoverCommitted() throws Exception {
    if (sql == null || app == null || !app.isAlive() || buyers.isEmpty()) return;
    var owners = new HashMap<String, Buyer>();
    buyers.forEach(b -> owners.put(b.owner, b));
    var requests = new LinkedHashMap<String, Attempt>();
    journal.forEach(a -> requests.putIfAbsent(a.key, a));
    int found = 0, closed = 0;
    for (var a : requests.values()) {
      var receipt =
          must(
              buyer(
                  a.buyer,
                  "failure-lookup",
                  a.sequence,
                  1,
                  "GET",
                  "/orders/by-request/" + a.key,
                  null,
                  id(),
                  120));
      if (!receipt.s("status").equals("created")) continue;
      found++;
      var trade = one("trade", a.buyer.owner, receipt.obj("trade").s("trade_no"));
      if (!trade.s("status").equals("pending_payment")) continue;
      String no = trade.rows("orders").getFirst().s("order_no");
      must(
          buyer(
              a.buyer,
              "failure-cancel",
              a.sequence,
              1,
              "POST",
              "/orders/" + no + "/cancel",
              d(),
              "close-" + a.key,
              120));
      closed++;
    }
    // 秒杀内部订单也有原键回执；以本轮合成买家范围关掉已提交的残留，保留所有证据。
    for (var row :
        sql.query(
            "select owner,payload from records where kind='trade'",
            (r, i) -> Map.entry(r.getString(1), parse(r.getString(2))))) {
      var b = owners.get(row.getKey());
      var t = row.getValue();
      if (b != null && t.s("status").equals("pending_payment")) {
        must(
            buyer(
                b,
                "failure-cancel",
                0,
                1,
                "POST",
                "/orders/" + t.rows("orders").getFirst().s("order_no") + "/cancel",
                d(),
                "recover-" + t.s("trade_no"),
                120));
        closed++;
      }
    }
    Files.writeString(
        dir.resolve("recovery.json"),
        json(
            d(
                "state",
                "completed",
                "initial_failure_preserved",
                true,
                "request_keys",
                requests.size(),
                "committed_request_keys",
                found,
                "pending_trades_closed",
                closed,
                "note",
                "仅清理本轮已提交未付款交易；未完成请求与活动保留在隔离库，不作为通过")));
  }

  void state(String status, String error) throws IOException {
    var tmp = dir.resolve("status.tmp");
    Files.writeString(
        tmp,
        json(
            d(
                "state",
                status,
                "run",
                prefix,
                "scenario",
                stage,
                "completed_stages",
                stages.size(),
                "requests_recorded",
                sampleCount.get(),
                "started_at",
                began.toString(),
                "updated_at",
                Doc.now(),
                "error",
                error)));
    Files.move(
        tmp,
        dir.resolve("status.json"),
        StandardCopyOption.REPLACE_EXISTING,
        StandardCopyOption.ATOMIC_MOVE);
  }

  public void close() throws Exception {
    sampler.shutdown();
    require(sampler.awaitTermination(10, TimeUnit.SECONDS), "资源采样器未退出");
    resources.flush();
    boolean resourceError = resources.checkError();
    resources.close();
    journalFile.close();
    errorsFile.close();
    raw.flush();
    raw.close();
    if (app != null && app.isAlive()) {
      app.destroy();
      if (!app.waitFor(45, TimeUnit.SECONDS)) {
        app.destroyForcibly();
        require(app.waitFor(10, TimeUnit.SECONDS), "测试进程仍存活");
      }
    }
    if (source != null) source.close();
    if (h2 != null) h2.stop();
    http.close();
    require(!resourceError, "资源采样日志写入失败");
  }

  public static void main(String[] args) throws Exception {
    if (args.length != 5) throw new IllegalArgumentException("参数：输出目录 并发列表 持续秒数 场景列表 超时秒数");
    var sizes = Arrays.stream(args[1].split(",")).map(Integer::parseInt).toList();
    int seconds = Integer.parseInt(args[2]), timeout = Integer.parseInt(args[4]);
    require(!sizes.isEmpty() && sizes.stream().allMatch(n -> n >= 2 && n <= 1000), "并发范围 2–1000");
    require(sizes.stream().distinct().count() == sizes.size(), "并发规模不能重复");
    require(seconds >= 1 && seconds <= 600 && timeout >= 1 && timeout <= 120, "时长范围错误");
    var scenarios = args[3].equals("all") ? ALL : Arrays.asList(args[3].split(","));
    require(!scenarios.isEmpty() && ALL.containsAll(scenarios), "场景范围错误");
    require(scenarios.stream().distinct().count() == scenarios.size(), "场景不能重复");
    try (var test = new Capacity(Path.of(args[0]), timeout)) {
      test.run(sizes, seconds, scenarios);
    }
  }
}
