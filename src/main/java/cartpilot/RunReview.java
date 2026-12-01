package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.time.format.DateTimeParseException;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ai/runs")
class RunReview {
  private static final List<String> OPTIONS = List.of("工具选择", "事实依据", "授权与确认", "运行失败", "回复质量");
  private static final String PRIVATE = "原文仅对会话持有人可见";
  final Store db;
  final Backoffice office;
  final Evaluations evaluations;

  RunReview(Store db, Backoffice office, Evaluations evaluations) {
    this.db = db;
    this.office = office;
    this.evaluations = evaluations;
  }

  Doc find(String id) {
    var result =
        db.sql.query(
            "select payload from records where kind='run' and id=?",
            (rs, i) -> parse(rs.getString(1)),
            id);
    if (result.size() != 1) throw Fault.missing();
    return result.getFirst();
  }

  static long stamp(Doc run, String field) {
    return ((Number) run.get(field)).longValue();
  }

  static Set<String> tools(Doc run) {
    var names = new TreeSet<String>();
    for (var e : run.rows("events"))
      if (e.s("type").equals("tool.started")) names.add(e.obj("tool").s("tool"));
    return names;
  }

  Doc row(Doc run, Doc review) {
    long started = stamp(run, "started");
    return d(
        "id",
        run.s("id"),
        "actor",
        run.getOrDefault("actor", "历史匿名用户"),
        "role",
        run.s("role"),
        "trigger",
        "user",
        "status",
        run.s("status"),
        "first_message",
        PRIVATE,
        "tools",
        run.rows("events").stream().filter(e -> "tool.started".equals(e.s("type"))).count(),
        "tokens",
        run.get("tokens"),
        "duration_ms",
        run.containsKey("finished") ? stamp(run, "finished") - started : null,
        "created_at",
        Instant.ofEpochMilli(started).toString(),
        "labels",
        review.getOrDefault("labels", List.of()));
  }

  @GetMapping
  Doc list(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size,
      @RequestParam Map<String, String> query) {
    long from;
    try {
      from = query.containsKey("from") ? Instant.parse(query.get("from")).toEpochMilli() : 0;
    } catch (DateTimeParseException e) {
      throw Fault.bad("from");
    }
    var rows = new ArrayList<Doc>();
    var choices = new TreeSet<String>();
    var labels = new HashMap<String, Doc>();
    for (var review : db.list("run-review", "ops")) labels.put(review.s("id"), review);
    for (var run : office.all("run")) {
      var names = tools(run);
      choices.addAll(names);
      var view = row(run, labels.getOrDefault(run.s("id"), d()));
      String actor = query.getOrDefault("actor", "");
      if (stamp(run, "started") < from
          || (!actor.isBlank() && !view.s("actor").equals(actor) && !view.s("id").equals(actor)))
        continue;
      if (!query.getOrDefault("tool", "").isBlank() && !names.contains(query.get("tool"))) continue;
      if (!query.getOrDefault("label", "").isBlank()
          && !((List<?>) view.get("labels")).contains(query.get("label"))) continue;
      if (!query.getOrDefault("status", "").isBlank()
          && !run.s("status").equals(query.get("status"))) continue;
      rows.add(view);
    }
    rows.sort(Comparator.comparing((Doc r) -> Instant.parse(r.s("created_at"))).reversed());
    return Backoffice.page(rows, page, size).with("labels", OPTIONS, "tools", choices);
  }

  @GetMapping("/{id}")
  Doc detail(@PathVariable String id) {
    var run = find(id);
    var view = row(run, db.find("run-review", "ops", id).orElse(d()));
    var steps = new ArrayList<Doc>();
    steps.add(
        d("kind", "message", "role", "user", "content", PRIVATE, "time", view.s("created_at")));
    for (var event : run.rows("events")) {
      Object time =
          event.getOrDefault(
              "at",
              run.containsKey("finished")
                  ? Instant.ofEpochMilli(stamp(run, "finished")).toString()
                  : view.s("created_at"));
      switch (event.s("type")) {
        case "message.delta" ->
            steps.add(d("kind", "message", "role", "assistant", "content", PRIVATE, "time", time));
        case "tool.finished" -> {
          var t = event.obj("tool");
          steps.add(
              d(
                  "kind",
                  "tool",
                  "tool",
                  t.s("tool"),
                  "status",
                  t.s("status"),
                  "args",
                  "调用参数已隐藏",
                  "result",
                  "返回内容已隐藏",
                  "latency_ms",
                  t.get("duration_ms"),
                  "time",
                  time));
        }
        case "proposal.created" -> {
          var proposal = event.obj("proposal");
          steps.add(
              d(
                  "kind",
                  "proposal",
                  "title",
                  proposal.s("kind"),
                  "status",
                  proposal.s("status"),
                  "time",
                  time));
        }
      }
    }
    return view.with(
        "model",
        run.s("model"),
        "model_calls",
        run.rows("model_calls"),
        "tokens_in",
        run.get("tokens_in"),
        "tokens_out",
        run.get("tokens_out"),
        "metering_status",
        run.containsKey("tokens") ? "available" : "unavailable",
        "steps",
        steps,
        "label_options",
        OPTIONS,
        "suites",
        evaluations.suiteChoices(),
        "candidates",
        evaluations.candidates(id));
  }

  @PostMapping("/{id}/label")
  Doc label(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    Object input = body.get("labels");
    if (!(input instanceof List<?> labels)
        || labels.isEmpty()
        || labels.size() > OPTIONS.size()
        || !OPTIONS.containsAll(labels)
        || new HashSet<>(labels).size() != labels.size()) throw Fault.bad("labels");
    if (body.s("note").length() > 300) throw Fault.bad("说明或评测集");
    return db.once(
        owner,
        "run-label/" + id,
        key,
        body,
        () -> {
          var run = find(id);
          if (!body.s("suite_id").isBlank())
            evaluations.nominate(
                run,
                body.s("suite_id"),
                String.join("、", labels.stream().map(String::valueOf).toList()),
                body.s("note"),
                owner);
          var review =
              d("id", id, "labels", labels, "note", body.s("note"), "author", owner, "at", now());
          db.put("run-review", "ops", id, review);
          db.put("run-label-log", id, id(), review);
          return d("id", id, "labels", labels);
        });
  }
}
