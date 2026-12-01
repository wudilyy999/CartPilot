package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.message.Msg;
import io.agentscope.core.model.*;
import java.nio.charset.StandardCharsets;
import java.time.*;
import java.util.*;
import java.util.concurrent.atomic.*;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.web.bind.annotation.*;
import reactor.core.publisher.Flux;
import reactor.core.scheduler.Schedulers;

@RestController
@RequestMapping("/api/admin/v1/ai/model-routes")
class ModelRoutes {
  static final List<String> SCENES =
      List.of("buyer_chat", "merchant_chat", "product_enrich", "evaluation");
  static final int MAX_OUTPUT = 1024;
  final Store db;
  final String defaultModel, key, url;
  final Set<String> choices;

  ModelRoutes(
      Store db,
      @Value("${cartpilot.model.name}") String defaultModel,
      @Value("${cartpilot.model.key}") String key,
      @Value("${cartpilot.model.url}") String url,
      @Value("${CARTPILOT_MODEL_CHOICES:}") String names) {
    this.db = db;
    this.defaultModel = defaultModel;
    this.key = key;
    this.url = url;
    var models = new TreeSet<String>();
    for (String name : names.split(",")) if (!name.isBlank()) models.add(name.strip());
    if (!defaultModel.isBlank()) models.add(defaultModel);
    choices = Set.copyOf(models);
    // 本地模式只有一个进程。上次进程终止时保留的预算转入未知用量，以免重启释放同一笔预算两次。
    db.write(
        () -> {
          for (var reservation : db.list("model-hold", "platform"))
            settle(reservation, null, "interrupted");
          return null;
        });
  }

  Doc policy(String scene) {
    if (!SCENES.contains(scene)) throw Fault.missing();
    return db.find("model-route", "platform", scene)
        .orElseGet(
            () ->
                d(
                    "scene",
                    scene,
                    "primary",
                    defaultModel,
                    "fallback",
                    "",
                    "timeout_ms",
                    20000,
                    "daily_quota_tokens",
                    1000000,
                    "version",
                    1));
  }

  private String breaker(Doc circuit) {
    if (!circuit.containsKey("open_until")) return "closed";
    return Instant.now().isBefore(Instant.parse(circuit.s("open_until"))) ? "open" : "half_open";
  }

  @GetMapping
  Doc list() {
    return items(
            SCENES.stream()
                .map(
                    scene -> {
                      var p = policy(scene);
                      return p.with(
                          "breaker",
                          breaker(db.find("model-circuit", scene, p.s("primary")).orElse(d())));
                    })
                .toList())
        .with("models", choices);
  }

  @PutMapping("/{scene}")
  Doc configure(
      @RequestAttribute String owner,
      @PathVariable String scene,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String requestKey) {
    String primary = body.need("primary"), fallback = body.s("fallback");
    if (!choices.contains(primary)
        || (!fallback.isBlank() && (!choices.contains(fallback) || primary.equals(fallback))))
      throw Fault.bad("模型未列入许可清单");
    int quota = Shipping.bounded(body, "daily_quota_tokens", 1, 100000000),
        timeout = Shipping.bounded(body, "timeout_ms", 1000, 120000);
    return db.once(
        owner,
        "model-route/" + scene,
        requestKey,
        body,
        () -> {
          var p = policy(scene);
          return db.put(
              "model-route",
              "platform",
              scene,
              p.with(
                  "primary",
                  primary,
                  "fallback",
                  fallback,
                  "daily_quota_tokens",
                  quota,
                  "timeout_ms",
                  timeout,
                  "version",
                  p.n("version") + 1));
        });
  }

  record Ticket(Doc record, int output) {}

  long size(Object value) {
    return json(value).getBytes(StandardCharsets.UTF_8).length;
  }

  Ticket reserve(Doc policy, String model, long promptBytes) {
    String scene = policy.s("scene"), day = LocalDate.now(ZoneOffset.UTC).toString();
    return db.write(
        () -> {
          AiSwitches.requireEnabled(db, scene);
          var circuit = db.find("model-circuit", scene, model).orElse(d());
          String state = breaker(circuit);
          if (state.equals("open") || state.equals("half_open") && !circuit.s("probe").isBlank())
            throw new Fault(503, "CIRCUIT_OPEN", "模型暂时熔断");
          var ledger =
              db.find("model-budget", scene, day).orElse(d("used", 0L, "held", 0L, "unknown", 0L));
          long left =
              policy.n("daily_quota_tokens")
                  - SettlementCycles.amount(ledger, "used")
                  - SettlementCycles.amount(ledger, "held");
          // UTF-8 字节数作为输入预算估计，同时为角色和协议包装留出固定余量。
          long input = promptBytes + 64;
          int output = (int) Math.min(MAX_OUTPUT, left - input);
          if (left <= input || output <= 0) throw new Fault(429, "MODEL_QUOTA", "场景当日模型预算不足");
          long hold = input + output;
          String id = id();
          var record =
              d(
                  "id",
                  id,
                  "scene",
                  scene,
                  "model",
                  model,
                  "day",
                  day,
                  "circuit_epoch",
                  circuit.s("epoch"),
                  "reserved",
                  hold,
                  "started_at",
                  now());
          db.put(
              "model-budget",
              scene,
              day,
              ledger.with("held", SettlementCycles.amount(ledger, "held") + hold));
          db.put("model-hold", "platform", id, record);
          if (state.equals("half_open"))
            db.put("model-circuit", scene, model, circuit.with("probe", id));
          return new Ticket(record, output);
        });
  }

  void settle(Doc ticket, ChatUsage usage, String outcome) {
    db.write(
        () -> {
          String id = ticket.s("id"),
              scene = ticket.s("scene"),
              day = ticket.s("day"),
              model = ticket.s("model");
          if (db.find("model-hold", "platform", id).isEmpty()) return null;
          var ledger = db.one("model-budget", scene, day);
          long held = SettlementCycles.amount(ticket, "reserved"),
              charged = usage == null ? held : usage.getTotalTokens();
          db.put(
              "model-budget",
              scene,
              day,
              ledger.with(
                  "held",
                  SettlementCycles.amount(ledger, "held") - held,
                  "used",
                  SettlementCycles.amount(ledger, "used") + charged,
                  "unknown",
                  SettlementCycles.amount(ledger, "unknown") + (usage == null ? held : 0)));
          db.put(
              "model-call",
              scene,
              id,
              ticket.with(
                  "finished_at",
                  now(),
                  "outcome",
                  outcome,
                  "tokens_in",
                  usage == null ? null : usage.getInputTokens(),
                  "tokens_out",
                  usage == null ? null : usage.getOutputTokens(),
                  "charged_budget",
                  charged));
          db.del("model-hold", "platform", id);
          var circuit = db.find("model-circuit", scene, model).orElse(d("failures", 0));
          // 在途的旧请求照常结算费用，只允许本轮的请求改变熔断状态。
          if (!ticket.s("circuit_epoch").equals(circuit.s("epoch"))) return null;
          if (outcome.equals("succeeded")) {
            if (circuit.containsKey("open_until") || circuit.n("failures") > 0) {
              // 同一窗口内成功会清零连续失败计数。探测恢复时切换代次。
              String epoch = circuit.containsKey("open_until") ? id() : circuit.s("epoch");
              db.put("model-circuit", scene, model, d("failures", 0, "epoch", epoch));
            }
          } else if (outcome.equals("failed") || id.equals(circuit.s("probe"))) {
            int failures = circuit.n("failures") + 1;
            var next = d("failures", failures, "epoch", circuit.s("epoch"));
            if (failures >= 3)
              next =
                  next.with("epoch", id(), "open_until", Instant.now().plusSeconds(60).toString());
            db.put("model-circuit", scene, model, next);
          }
          return null;
        });
  }

  Model runtime(Doc policy) {
    return new Model() {
      private volatile String selected = policy.s("primary");

      public String getModelName() {
        return selected;
      }

      public Flux<ChatResponse> stream(
          List<Msg> messages, List<ToolSchema> tools, GenerateOptions options) {
        long bytes =
            messages.stream().mapToLong(m -> size(m.getContent()) + 32).sum()
                + size(tools == null ? List.of() : tools);
        String primary = policy.s("primary"), fallback = policy.s("fallback");
        var first = attempt(primary, bytes, messages, tools, options);
        return first.onErrorResume(
            error -> {
              if (fallback.isBlank()
                  || error instanceof Fault fault && !fault.code.equals("CIRCUIT_OPEN"))
                return Flux.error(error);
              return attempt(fallback, bytes, messages, tools, options);
            });
      }

      private Flux<ChatResponse> attempt(
          String name,
          long bytes,
          List<Msg> messages,
          List<ToolSchema> tools,
          GenerateOptions options) {
        return Flux.defer(
                () -> {
                  selected = name;
                  var ticket = reserve(policy, name, bytes);
                  var usage = new AtomicReference<ChatUsage>();
                  var timeout = Duration.ofMillis(policy.n("timeout_ms"));
                  var opt =
                      GenerateOptions.mergeOptions(
                          GenerateOptions.builder()
                              .maxTokens(ticket.output)
                              .executionConfig(
                                  ExecutionConfig.builder().maxAttempts(1).timeout(timeout).build())
                              .build(),
                          options);
                  var model =
                      OpenAIChatModel.builder().apiKey(key).modelName(name).baseUrl(url).stream(
                              false)
                          .build();
                  // 缓冲单次非流式响应。只有整个响应成功后才将工具请求交给 AgentScope。
                  return Flux.defer(() -> model.stream(messages, tools, opt))
                      .timeout(timeout)
                      .doOnNext(
                          reply -> {
                            if (reply.getUsage() != null) usage.set(reply.getUsage());
                          })
                      .publishOn(Schedulers.boundedElastic())
                      .collectList()
                      .doOnSuccess(replies -> settle(ticket.record, usage.get(), "succeeded"))
                      .doOnError(error -> settle(ticket.record, usage.get(), "failed"))
                      .doOnCancel(() -> settle(ticket.record, usage.get(), "cancelled"))
                      .flatMapMany(Flux::fromIterable);
                })
            .subscribeOn(Schedulers.boundedElastic());
      }
    };
  }
}
