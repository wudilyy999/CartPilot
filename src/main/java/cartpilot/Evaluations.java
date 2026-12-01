package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.ReActAgent;
import jakarta.annotation.PreDestroy;
import java.time.*;
import java.util.*;
import java.util.concurrent.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ai")
class Evaluations {
  static final int LIMIT = 20;
  final Store db;
  final Assistants assistants;
  final ExecutorService worker = Executors.newSingleThreadExecutor();

  Evaluations(Store db, Assistants assistants) {
    this.db = db;
    this.assistants = assistants;
    db.write(
        () -> {
          db.find("eval-active", "platform", "run")
              .ifPresent(
                  active -> {
                    var run = db.one("eval-run", "platform", active.s("id"));
                    db.put(
                        "eval-run",
                        "platform",
                        run.s("id"),
                        run.with("status", "finished", "error", "服务重启中断评测", "finished_at", now()));
                    db.del("eval-active", "platform", "run");
                  });
          return null;
        });
  }

  @PreDestroy
  void close() {
    worker.shutdownNow();
  }

  List<Doc> suiteChoices() {
    return db.list("eval-suite", "platform").stream()
        .map(row -> d("id", row.s("id"), "name", row.s("name")))
        .toList();
  }

  List<Doc> candidates(String run) {
    return db.list("eval-candidate", "platform").stream()
        .filter(row -> run.isEmpty() || row.s("run_id").equals(run))
        .toList();
  }

  void nominate(Doc run, String suite, String label, String note, String actor) {
    var pool = db.one("eval-suite", "platform", suite);
    if (!pool.s("role").equals("platform") && !pool.s("role").equals(run.s("role")))
      throw Fault.conflict("评测集角色不一致");
    String id = id();
    db.put(
        "eval-candidate",
        "platform",
        id,
        d(
            "id",
            id,
            "run_id",
            run.s("id"),
            "label",
            label,
            "note",
            note,
            "suite_id",
            suite,
            "created_at",
            now(),
            "created_by",
            actor));
  }

  @GetMapping("/eval-suites")
  Doc suites() {
    boolean available = assistants.enabled() && AiSwitches.enabled(db, "evaluation");
    return items(db.list("eval-suite", "platform"))
        .with(
            "models",
            available ? assistants.routes.choices : List.of(),
            "routes_unavailable",
            !available,
            "candidates",
            candidates(""));
  }

  @PostMapping("/eval-suites")
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String name = Shipping.text(body, "name", 60), role = body.need("role");
    if (!Set.of("buyer", "merchant", "platform").contains(role)) throw Fault.bad("role");
    return db.once(
        owner,
        "new-eval-suite",
        key,
        body,
        () -> {
          if (db.list("eval-suite", "platform").stream().anyMatch(s -> s.s("name").equals(name)))
            throw Fault.conflict("同名评测集已存在");
          String id = id();
          return db.put(
              "eval-suite",
              "platform",
              id,
              d("id", id, "name", name, "role", role, "case_count", 0, "version", 1));
        });
  }

  @PostMapping("/eval-cases/{id}/approve")
  Doc approve(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String prompt = Shipping.text(body, "prompt", 1000),
        expected = Shipping.text(body, "expected", 1000);
    return db.once(
        owner,
        "qualify-case/" + id,
        key,
        body,
        () -> {
          var candidate = db.one("eval-candidate", "platform", id);
          String suite = candidate.s("suite_id");
          var pool = db.one("eval-suite", "platform", suite);
          if (pool.n("case_count") >= LIMIT) throw Fault.conflict("每组最多 20 个用例");
          var approved =
              d(
                  "id",
                  id,
                  "suite_id",
                  suite,
                  "title",
                  candidate.s("label"),
                  "prompt",
                  prompt,
                  "expected",
                  expected,
                  "approved_at",
                  now(),
                  "approved_by",
                  owner);
          db.put("eval-case", suite, id, approved);
          db.del("eval-candidate", "platform", id);
          db.put(
              "eval-suite",
              "platform",
              suite,
              pool.with("case_count", pool.n("case_count") + 1, "version", pool.n("version") + 1));
          return d("id", id, "suite_id", suite, "status", "approved");
        });
  }

  static Doc summary(Doc run) {
    var view = run.with();
    view.remove("cases");
    view.remove("model_calls");
    return view;
  }

  @GetMapping("/eval-runs")
  Doc runs() {
    return items(
        db.list("eval-run", "platform").stream()
            .map(Evaluations::summary)
            .sorted(Comparator.comparing((Doc r) -> r.s("started_at")).reversed())
            .toList());
  }

  @GetMapping("/eval-runs/{id}")
  Doc run(@PathVariable String id) {
    return db.one("eval-run", "platform", id);
  }

  @PostMapping("/eval-runs")
  Doc start(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String suite = body.need("suite_id"), model = body.need("model"), id = id();
    AiSwitches.requireEnabled(db, "evaluation");
    if (!assistants.enabled() || !assistants.routes.choices.contains(model))
      throw new Fault(503, "DEGRADED", "所选模型未配置");
    var receipt =
        db.once(
            owner,
            "start-eval",
            key,
            body,
            () -> {
              if (db.find("eval-active", "platform", "run").isPresent())
                throw Fault.conflict("已有评测运行中");
              var pool = db.one("eval-suite", "platform", suite);
              var cases = db.list("eval-case", suite);
              if (cases.isEmpty() || cases.size() > LIMIT) throw Fault.conflict("请先确认合成用例");
              db.put(
                  "eval-input",
                  "platform",
                  id,
                  d(
                      "cases",
                      cases,
                      "route",
                      assistants
                          .routes
                          .policy("evaluation")
                          .with("primary", model, "fallback", "")));
              db.put("eval-active", "platform", "run", d("id", id));
              var pending =
                  cases.stream()
                      .map(
                          c ->
                              d(
                                  "id",
                                  c.s("id"),
                                  "title",
                                  c.s("title"),
                                  "passed",
                                  null,
                                  "duration_ms",
                                  null))
                      .toList();
              db.put(
                  "eval-run",
                  "platform",
                  id,
                  d(
                      "id",
                      id,
                      "suite_id",
                      suite,
                      "suite_version",
                      pool.n("version"),
                      "model",
                      model,
                      "status",
                      "running",
                      "started_at",
                      now(),
                      "success_rate",
                      null,
                      "p95_ms",
                      null,
                      "evaluator",
                      "exact-trim-v1",
                      "cases",
                      pending,
                      "model_calls",
                      List.of()));
              return d("id", id);
            });
    if (id.equals(receipt.s("id"))) worker.execute(() -> execute(id));
    return summary(run(receipt.s("id")));
  }

  private void execute(String id) {
    var snapshot = db.one("eval-input", "platform", id);
    var cases = snapshot.rows("cases");
    var routed = assistants.routes.runtime(snapshot.obj("route"));
    var results = new ArrayList<Doc>();
    var calls = new ArrayList<Doc>();
    var times = new ArrayList<Long>();
    int passed = 0;
    for (var c : cases) {
      if (Thread.currentThread().isInterrupted()) break;
      long start = System.nanoTime();
      boolean correct = false;
      String failure = null;
      Object input = null, output = null;
      try {
        var agent =
            ReActAgent.builder()
                .name("CartPilotEvaluator")
                .sysPrompt("回答合成电商评测输入。只输出请求的答案，不执行外部操作。")
                .model(routed)
                .maxIters(1)
                .build();
        var reply =
            agent
                .call(Assistants.msg(d("role", "user", "content", c.s("prompt"))))
                .block(Duration.ofSeconds(20));
        var usage = reply.getChatUsage();
        if (usage != null) {
          input = usage.getInputTokens();
          output = usage.getOutputTokens();
        }
        correct = c.s("expected").strip().equals(reply.getTextContent().strip());
        if (!correct) failure = "回答与预期不匹配";
      } catch (Exception unavailable) {
        failure = "模型响应失败或超时";
      }
      long duration = TimeUnit.NANOSECONDS.toMillis(System.nanoTime() - start);
      times.add(duration);
      if (correct) passed++;
      results.add(
          d(
              "id",
              c.s("id"),
              "title",
              c.s("title"),
              "passed",
              correct,
              "failure",
              failure,
              "duration_ms",
              duration));
      calls.add(
          d(
              "case_id",
              c.s("id"),
              "model",
              routed.getModelName(),
              "tokens_in",
              input,
              "tokens_out",
              output,
              "cost_micros",
              null));
    }
    Collections.sort(times);
    int successes = passed;
    db.write(
        () -> {
          var finished =
              run(id)
                  .with(
                      "status",
                      "finished",
                      "finished_at",
                      now(),
                      "cases",
                      results,
                      "model_calls",
                      calls,
                      "success_rate",
                      (double) successes / cases.size(),
                      "p95_ms",
                      times.isEmpty() ? null : times.get((int) Math.ceil(times.size() * 0.95) - 1));
          if (results.size() != cases.size()) finished.put("error", "评测被中断");
          db.put("eval-run", "platform", id, finished);
          String suite = finished.s("suite_id");
          var pool = db.one("eval-suite", "platform", suite);
          db.put("eval-suite", "platform", suite, pool.with("last_run", summary(finished)));
          db.del("eval-active", "platform", "run");
          return null;
        });
  }
}
