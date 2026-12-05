package cartpilot;

import static cartpilot.Doc.*;

import java.nio.file.*;
import java.util.*;
import java.util.stream.Collectors;

/** 独立读取原始 CSV 复算统计和阶段完整性，不使用驱动的 Meter 或其百分位函数。 */
public final class CapacityReport {
  record Sample(
      String stage,
      String phase,
      int actor,
      int sequence,
      int attempt,
      long start,
      long end,
      int status,
      String code,
      String reference) {}

  static void check(boolean condition, String message) {
    if (!condition) throw new AssertionError(message);
  }

  static double number(Doc row, String key) {
    return Double.parseDouble(row.s(key));
  }

  static void equal(double expected, double actual, double tolerance, String name) {
    check(
        Double.isFinite(actual) && Math.abs(expected - actual) <= tolerance,
        name + ": " + expected + " / " + actual);
  }

  static Sample sample(String line) {
    String[] c = line.split(",", -1);
    check(c.length == 10, "原始请求列数错误");
    var row =
        new Sample(
            c[0],
            c[1],
            Integer.parseInt(c[2]),
            Integer.parseInt(c[3]),
            Integer.parseInt(c[4]),
            Long.parseLong(c[5]),
            Long.parseLong(c[6]),
            Integer.parseInt(c[7]),
            c[8],
            c[9]);
    check(row.end >= row.start && row.attempt >= 1, "原始请求时间或尝试次数错误");
    return row;
  }

  static double quantile(List<Sample> rows, double p) {
    var times = rows.stream().mapToLong(r -> r.end - r.start).sorted().toArray();
    return times.length == 0 ? 0 : times[(int) Math.ceil(times.length * p) - 1] / 1e6;
  }

  static int peak(List<Sample> rows) {
    var edges = new ArrayList<long[]>();
    rows.forEach(
        r -> {
          edges.add(new long[] {r.start, 1});
          edges.add(new long[] {r.end, -1});
        });
    edges.sort(Comparator.<long[]>comparingLong(r -> r[0]).thenComparingLong(r -> r[1]));
    int active = 0, peak = 0;
    for (var edge : edges) {
      active += (int) edge[1];
      check(active >= 0, "并发区间不合法");
      peak = Math.max(peak, active);
    }
    check(active == 0, "并发区间未闭合");
    return peak;
  }

  static void verifyPhase(Doc report, List<Sample> rows) {
    check(!rows.isEmpty(), "统计阶段缺少原始请求");
    long start = rows.stream().mapToLong(Sample::start).min().orElseThrow(),
        end = rows.stream().mapToLong(Sample::end).max().orElseThrow();
    double seconds = Math.max(.000001, (end - start) / 1e9);
    long ok =
        rows.stream().filter(r -> r.status >= 200 && r.status < 300 && r.code.equals("OK")).count();
    equal(rows.size(), number(report, "requests"), 0, "requests");
    equal(ok, number(report, "responses_2xx"), 0, "responses_2xx");
    equal(start, number(report, "window_start_ns"), 0, "window_start_ns");
    equal(end, number(report, "window_end_ns"), 0, "window_end_ns");
    equal(seconds, number(report, "measured_seconds"), 1e-9, "phase seconds");
    equal(rows.size() / seconds, number(report, "request_rps"), 1e-7, "phase request_rps");
    equal(ok / seconds, number(report, "success_rps"), 1e-7, "phase success_rps");
    equal(peak(rows), number(report, "client_peak_in_flight"), 0, "client peak");
    for (double p : List.of(.5, .95, .99))
      equal(
          quantile(rows, p),
          number(report, "p" + (int) (p * 100) + "_ms"),
          .001,
          "latency percentile");
    var codes = new TreeMap<String, Long>();
    rows.forEach(r -> codes.merge(r.status + "/" + r.code, 1L, Long::sum));
    var actual = report.obj("codes");
    check(codes.keySet().equals(actual.keySet()), "错误分类不完整");
    codes.forEach((code, count) -> equal(count, number(actual, code), 0, "code " + code));
    equal(
        rows.stream().filter(r -> r.code.equals("TIMEOUT")).count(),
        number(report, "timeouts"),
        0,
        "timeouts");
    equal(
        rows.stream().filter(r -> r.code.equals("TRANSPORT")).count(),
        number(report, "transport_errors"),
        0,
        "transport_errors");
    equal(
        rows.stream().filter(r -> r.status >= 500).count(),
        number(report, "service_errors"),
        0,
        "service_errors");
  }

  static List<String[]> csv(Path file, int columns) throws Exception {
    var lines = Files.readAllLines(file);
    check(!lines.isEmpty(), "缺少 CSV 表头：" + file.getFileName());
    var rows = new ArrayList<String[]>();
    for (String line : lines.subList(1, lines.size())) {
      String[] row = line.split(",", -1);
      check(row.length == columns, "审计 CSV 列数错误");
      rows.add(row);
    }
    return rows;
  }

  static Path artifact(Path dir, String name) {
    check(name.matches("[a-z0-9_-]+\\.csv"), "审计文件名无效");
    return dir.resolve(name);
  }

  static void verifyOrderAudits(Path dir, Doc stage) throws Exception {
    var audit = stage.obj("audit");
    var files = (List<?>) audit.get("order_audit_files");
    check(files != null && !files.isEmpty(), "缺少订单逐单审计文件");
    List<String[]> lastClosed = List.of();
    for (Object name : files) {
      var rows = csv(artifact(dir, name.toString()), 9);
      check(rows.stream().map(r -> r[0]).distinct().count() == rows.size(), "订单审计交易号重复");
      for (var row : rows) {
        check(Integer.parseInt(row[4]) == 1, "压测订单数量不符");
        check(Integer.parseInt(row[7]) == 0, "未付款测试出现付款流水");
        if (row[8].equals("false")) {
          check(Integer.parseInt(row[5]) == 1, "预占流水不唯一");
          check(Integer.parseInt(row[6]) == (row[3].equals("closed") ? 1 : 0), "释放流水不唯一");
        }
      }
      if (name.toString().contains("-closed-")) lastClosed = rows;
    }
    String scenario = stage.s("scenario");
    if (!scenario.startsWith("notice-")) {
      int expected =
          scenario.startsWith("checkout-soak-")
              ? audit.n("audited_trades")
              : scenario.startsWith("stock-hot-")
                  ? audit.n("expected_trades")
                  : scenario.startsWith("flash-")
                      ? audit.n("activity_quantity")
                      : stage.n("offered_concurrency");
      check(lastClosed.size() == expected, "最终逐单关单审计数量不符");
      check(Boolean.TRUE.equals(audit.get("stock_restored")), "库存未恢复");
    }
  }

  static void verifyNotices(Path dir, Doc stage) throws Exception {
    var audit = stage.obj("audit");
    int n = stage.n("offered_concurrency");
    var rows = csv(artifact(dir, audit.s("notification_audit_file")), 13);
    check(rows.size() == n, "通知逐条审计数量不符");
    for (int col : List.of(0, 1, 2, 3, 4, 5)) {
      final int index = col;
      check(rows.stream().map(r -> r[index]).distinct().count() == n, "通知身份或业务号重复");
    }
    for (var row : rows) {
      for (int col = 6; col <= 10; col++) check(Integer.parseInt(row[col]) == 1, "通知触发、支付或流水重复");
      check(Long.parseLong(row[12]) >= Long.parseLong(row[11]), "消费时间倒序");
    }
    equal(n, number(audit, "notifications_after_replay"), 0, "notifications_after_replay");
    equal(0, number(audit, "unresolved_events"), 0, "unresolved_events");
  }

  static Doc verify(Path dir) throws Exception {
    var execution = parse(Files.readString(dir.resolve("execution-status.json")));
    check(
        execution.s("state").equals("passed") && execution.n("driver_exit_code") == 0,
        "Java 驱动没有成功退出");
    var status = parse(Files.readString(dir.resolve("status.json")));
    check(status.s("state").equals("passed") && status.s("error").isBlank(), "驱动未通过或缺少终态");
    var environment = parse(Files.readString(dir.resolve("environment.json")));
    check(
        status.s("run").equals(environment.s("run")) && !environment.s("source_commit").isBlank(),
        "缺少对应版本与环境原件");
    check(Boolean.TRUE.equals(environment.get("backend_separate_process")), "后端不是独立进程");
    var plan = parse(Files.readString(dir.resolve("plan.json")));
    var summary = parse(Files.readString(dir.resolve("summary.json")));
    check(status.s("run").equals(summary.s("run")), "报告属于不同运行");
    var expected = new HashSet<String>();
    for (Object n : (List<?>) plan.get("sizes"))
      for (Object scenario : (List<?>) plan.get("scenarios")) expected.add(scenario + "-" + n);
    check(
        expected.size()
            == ((List<?>) plan.get("sizes")).size() * ((List<?>) plan.get("scenarios")).size(),
        "计划重复");
    var stages = summary.rows("stages");
    check(
        stages.size() == expected.size()
            && stages.stream()
                .map(s -> s.s("scenario"))
                .collect(Collectors.toSet())
                .equals(expected),
        "运行阶段重复、缺失或越界");
    equal(expected.size(), number(status, "completed_stages"), 0, "completed_stages");
    var lines = Files.readAllLines(dir.resolve("requests.csv"));
    check(
        lines
            .getFirst()
            .equals(
                "stage,phase,buyer,sequence,attempt,start_ns,end_ns,http_status,code,reference"),
        "原始请求表头错误");
    var samples = lines.subList(1, lines.size()).stream().map(CapacityReport::sample).toList();
    equal(samples.size(), number(status, "requests_recorded"), 0, "requests_recorded");
    for (var stage : stages) {
      String name = stage.s("scenario");
      var groups =
          samples.stream()
              .filter(r -> r.stage.equals(name))
              .collect(Collectors.groupingBy(Sample::phase));
      var phases = stage.obj("phases");
      check(groups.keySet().equals(phases.keySet()), "阶段请求未全部纳入统计：" + name);
      for (var group : groups.entrySet()) verifyPhase(phases.obj(group.getKey()), group.getValue());
      long start = Long.parseLong(stage.s("measurement_start_ns")),
          end = Long.parseLong(stage.s("measurement_end_ns"));
      equal((end - start) / 1e9, number(stage, "measured_seconds"), 1e-9, "measurement seconds");
      String main =
          name.startsWith("cancel-")
              ? "cancel"
              : name.startsWith("notice-") ? "callback" : "submit";
      var rows = groups.getOrDefault(main, List.of());
      check(
          !rows.isEmpty() && rows.stream().allMatch(r -> r.start >= start && r.end <= end),
          "主测请求超出测量窗口");
      int n = stage.n("offered_concurrency");
      if (!name.startsWith("checkout-soak-"))
        check(rows.size() == n * (name.startsWith("checkout-retry-") ? 2 : 1), "主测请求数量缺失");
      else {
        check((end - start) / 1e9 >= plan.n("duration_seconds"), "持续负载提前结束");
        equal(0, number(stage.obj("audit"), "unresolved_orders"), 0, "unresolved_orders");
      }
      verifyOrderAudits(dir, stage);
      if (name.startsWith("notice-")) verifyNotices(dir, stage);
    }
    check(csv(dir.resolve("resources.csv"), 6).size() > 0, "缺少资源采样");
    check(Files.size(dir.resolve("gc.log")) > 0, "缺少后端 GC 原件");
    return d(
        "state",
        "passed",
        "run",
        status.s("run"),
        "verified_stages",
        stages.size(),
        "verified_requests",
        samples.size(),
        "verified_at",
        Doc.now());
  }

  public static void main(String[] args) throws Exception {
    check(args.length == 1, "参数：压测输出目录");
    Path dir = Path.of(args[0]);
    var result = verify(dir);
    Files.writeString(dir.resolve("report-verification.json"), json(result));
    System.out.println("CAPACITY REPORT " + json(result));
  }
}
