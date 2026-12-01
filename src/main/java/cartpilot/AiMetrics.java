package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.time.format.DateTimeParseException;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ai")
class AiMetrics {
  final Backoffice office;

  AiMetrics(Backoffice office) {
    this.office = office;
  }

  record Window(Instant start, Instant end) {
    static Instant parseDate(String date) {
      return date.length() == 10
          ? LocalDate.parse(date).atStartOfDay(ZoneOffset.UTC).toInstant()
          : Instant.parse(date);
    }

    static Window of(String from, String to) {
      try {
        Instant end = to.isBlank() ? Instant.now() : parseDate(to);
        Instant start = from.isBlank() ? end.minus(Duration.ofDays(7)) : parseDate(from);
        if (!start.isAfter(Instant.EPOCH)
            || !start.isBefore(end)
            || Duration.between(start, end).compareTo(Duration.ofDays(31)) > 0)
          throw Fault.bad("统计区间");
        return new Window(start, end);
      } catch (DateTimeParseException invalid) {
        throw Fault.bad("统计时间");
      }
    }

    boolean has(Instant time) {
      return !time.isBefore(start) && time.isBefore(end);
    }

    boolean has(String iso) {
      return !iso.isBlank() && has(Instant.parse(iso));
    }
  }

  static class Day {
    long runs, terminal, succeeded, duration;
  }

  static class Tool {
    long calls, failures;
    List<Long> latencies = new ArrayList<>();
  }

  static double ratio(long n, long total) {
    return total == 0 ? 0 : (double) n / total;
  }

  static String day(Instant time) {
    return time.atZone(ZoneOffset.UTC).toLocalDate().toString();
  }

  @GetMapping("/model-metering")
  Doc metering(@RequestParam String from, @RequestParam String to) {
    return items(callGroups(Window.of(from, to)))
        .with(
            "scope",
            "buyer_chat,merchant_chat,product_enrich,evaluation",
            "currency_pricing",
            "unconfigured");
  }

  List<Doc> callGroups(Window window) {
    var groups = new TreeMap<String, Doc>();
    for (var call : office.all("model-call"))
      groupCall(groups, window, call.s("scene"), call.s("started_at"), call);
    // 旧版调用还没有路由账本，沿用 SDK 钩子中的用量。
    for (var run : office.all("run"))
      if (!run.containsKey("route"))
        for (var call : run.rows("model_calls"))
          groupCall(groups, window, run.s("role") + "_chat", call.s("time"), call);
    return List.copyOf(groups.values());
  }

  private void groupCall(
      Map<String, Doc> groups, Window window, String scene, String time, Doc call) {
    if (!window.has(time)) return;
    String date = day(Instant.parse(time)), model = call.s("model");
    var group =
        groups.computeIfAbsent(
            date + "/" + scene + "/" + model,
            unused ->
                d(
                    "date",
                    date,
                    "scene",
                    scene,
                    "model",
                    model,
                    "calls",
                    0L,
                    "input_tokens",
                    0L,
                    "output_tokens",
                    0L,
                    "outcome_unknown",
                    0L,
                    "failed",
                    0L,
                    "cost_micros",
                    null));
    add(group, "calls", 1);
    if (call.get("tokens_in") instanceof Number input
        && call.get("tokens_out") instanceof Number output) {
      add(group, "input_tokens", input.longValue());
      add(group, "output_tokens", output.longValue());
    } else add(group, "outcome_unknown", 1);
    if (call.s("outcome").equals("failed")) add(group, "failed", 1);
  }

  static void add(Doc row, String key, long value) {
    row.put(key, ((Number) row.get(key)).longValue() + value);
  }

  @GetMapping("/metrics")
  Doc metrics(
      @RequestParam(defaultValue = "") String from, @RequestParam(defaultValue = "") String to) {
    var window = Window.of(from, to);
    var days = new TreeMap<String, Day>();
    for (var date = window.start.atZone(ZoneOffset.UTC).toLocalDate();
        date.atStartOfDay(ZoneOffset.UTC).toInstant().isBefore(window.end);
        date = date.plusDays(1)) days.put(date.toString(), new Day());
    var tools = new TreeMap<String, Tool>();
    long tokens = 0, unknown = 0, failedOrExhausted = 0;
    for (var group : callGroups(window)) {
      tokens +=
          ((Number) group.get("input_tokens")).longValue()
              + ((Number) group.get("output_tokens")).longValue();
      unknown += ((Number) group.get("outcome_unknown")).longValue();
    }
    for (var run : office.all("run")) {
      Instant started = Instant.ofEpochMilli(RunReview.stamp(run, "started"));
      if (!window.has(started)) continue;
      var day = days.get(day(started));
      day.runs++;
      if (run.get("finished") instanceof Number end) {
        day.terminal++;
        day.duration += end.longValue() - started.toEpochMilli();
      }
      if (run.s("status").equals("succeeded")) day.succeeded++;
      if (Set.of("failed", "budget_exhausted").contains(run.s("status"))) failedOrExhausted++;
      for (var event : run.rows("events"))
        if (event.s("type").equals("tool.finished")) {
          var tool = event.obj("tool");
          var counts = tools.computeIfAbsent(tool.s("tool"), k -> new Tool());
          counts.calls++;
          if (tool.s("status").equals("failed")) counts.failures++;
          if (tool.get("duration_ms") instanceof Number n) counts.latencies.add(n.longValue());
        }
    }
    var byTool = new ArrayList<Doc>();
    tools.forEach(
        (name, t) -> {
          Collections.sort(t.latencies);
          byTool.add(
              d(
                  "tool",
                  name,
                  "calls",
                  t.calls,
                  "error_rate",
                  ratio(t.failures, t.calls),
                  "p95_ms",
                  t.latencies.isEmpty()
                      ? null
                      : t.latencies.get((int) Math.ceil(0.95 * t.latencies.size()) - 1)));
        });
    byTool.sort(
        Comparator.comparingLong((Doc t) -> ((Number) t.get("calls")).longValue()).reversed());
    var daily = new ArrayList<Doc>();
    var total = new Day();
    days.forEach(
        (date, row) -> {
          daily.add(
              d(
                  "date",
                  date,
                  "runs",
                  row.runs,
                  "success_rate",
                  ratio(row.succeeded, row.terminal),
                  "cost_cents",
                  null));
          total.runs += row.runs;
          total.terminal += row.terminal;
          total.succeeded += row.succeeded;
          total.duration += row.duration;
        });
    long created = 0, approved = 0, decided = 0;
    for (var proposal : office.all("proposal")) {
      if (window.has(proposal.s("created_at"))) created++;
      if (window.has(proposal.s("decided_at"))) {
        decided++;
        if (proposal.s("status").equals("executed")) approved++;
      }
    }
    long triggered =
        office.all("reminder").stream().filter(r -> window.has(r.s("last_triggered_at"))).count();
    return d(
        "scope",
        "buyer_chat,merchant_chat",
        "runs",
        total.runs,
        "success_rate",
        ratio(total.succeeded, total.terminal),
        "avg_duration_ms",
        ratio(total.duration, total.terminal),
        "tokens",
        tokens,
        "cost_cents",
        null,
        "unmetered_calls",
        unknown,
        "degraded_count",
        failedOrExhausted,
        "proposals_created",
        created,
        "proposal_approval_rate",
        ratio(approved, decided),
        "automation_triggers",
        triggered,
        "daily",
        daily,
        "by_tool",
        byTool);
  }
}
