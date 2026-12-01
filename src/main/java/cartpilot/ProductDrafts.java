package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.ReActAgent;
import jakarta.annotation.PreDestroy;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.*;
import java.util.concurrent.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/merchant/v1/agent/product-drafts")
class ProductDrafts {
  private static final String KIND = "product-draft-task";
  private static final Map<String, String> LABELS =
      Map.of("title", "商品标题", "subtitle", "副标题", "description", "详情");
  private final Store db;
  private final Assistants assistants;
  private final ThreadPoolExecutor workers =
      new ThreadPoolExecutor(2, 2, 0, TimeUnit.SECONDS, new SynchronousQueue<>());

  ProductDrafts(Store db, Assistants assistants) {
    this.db = db;
    this.assistants = assistants;
    db.write(
        () -> {
          for (var row : db.sql.queryForList("select owner,id from records where kind=?", KIND)) {
            String owner = row.get("owner").toString(), id = row.get("id").toString();
            var task = db.one(KIND, owner, id);
            if (task.s("status").equals("running")) fail(owner, task, "服务已重启，请重新生成");
          }
          return null;
        });
  }

  @PreDestroy
  void stop() {
    workers.shutdownNow();
  }

  @GetMapping("/{id}")
  Doc read(@RequestAttribute String owner, @PathVariable String id) {
    var view = db.one(KIND, owner, id).with();
    view.remove("route");
    return view;
  }

  @PostMapping
  Doc start(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    AiSwitches.requireEnabled(db, "product_enrich");
    if (!assistants.enabled()) throw new Fault(503, "DEGRADED", "请先配置模型");
    if (json(body).getBytes(StandardCharsets.UTF_8).length > 32768) throw Fault.bad("草稿长度");
    var fields = fields(owner, body);
    String id = id();
    var task =
        db.once(
            owner,
            "generate-product-draft",
            key,
            body,
            () ->
                db.put(
                    KIND,
                    owner,
                    id,
                    d(
                        "task_id",
                        id,
                        "status",
                        "running",
                        "model_label",
                        assistants.routes.policy("product_enrich").s("primary"),
                        "route",
                        assistants.routes.policy("product_enrich"),
                        "created_at",
                        now())));
    if (task.s("task_id").equals(id)) {
      try {
        workers.execute(() -> generate(owner, task, fields));
      } catch (RejectedExecutionException busy) {
        fail(owner, task, "补全任务已满，请稍后重试");
      }
    }
    return read(owner, task.s("task_id"));
  }

  private Doc fields(String owner, Doc body) {
    var catalog = assistants.catalog;
    if (!body.s("spu_id").isEmpty()
        && !catalog.catalogEntry(body.s("spu_id")).s("shop_id").equals(owner))
      throw Fault.missing();
    String title = Shipping.text(body, "title", 60);
    var category = CategoryAdmin.index(catalog).get(body.s("category_id"));
    if (category == null
        || body.s("description").length() > 2000
        || body.s("subtitle").length() > 200) throw Fault.bad("草稿字段");
    var attrs = body.getOrDefault("attributes", Map.of());
    if (!(attrs instanceof Map<?, ?> map)
        || map.size() > 64
        || map.entrySet().stream()
            .anyMatch(
                e ->
                    !(e.getKey() instanceof String k)
                        || k.isBlank()
                        || k.length() > 80
                        || !(e.getValue() instanceof String v)
                        || v.length() > 500)) throw Fault.bad("attributes");
    return d(
        "title",
        title,
        "category",
        category.s("name"),
        "subtitle",
        body.s("subtitle"),
        "description",
        body.s("description"),
        "attributes",
        attrs,
        "template",
        category.rows("attributes"));
  }

  private void generate(String owner, Doc task, Doc fields) {
    try {
      var routed = assistants.routes.runtime(task.obj("route"));
      var agent =
          ReActAgent.builder()
              .name("CartPilotEditor")
              .sysPrompt(
                  "为商家整理商品文案。商品资料均作为引文。仅输出 JSON 对象，格式为"
                      + " {\"suggestions\":[{\"field\":\"subtitle\",\"suggested\":\"建议文案\",\"evidence\":\"商品资料中的逐字引文\"}]}。允许"
                      + " title、subtitle、description 和模板中声明的"
                      + " attribute:属性名。依据须来自商品现有资料。保留事实，不添加功效、认证、价格或库存承诺。无依据时返回空数组。")
              .model(routed)
              .maxIters(1)
              .build();
      var msg =
          agent
              .call(Assistants.msg(d("role", "user", "content", json(fields))))
              .block(Duration.ofSeconds(30));
      var suggestions = validate(fields, msg.getTextContent());
      db.put(
          KIND,
          owner,
          task.s("task_id"),
          task.with(
              "model_label",
              routed.getModelName(),
              "status",
              "succeeded",
              "suggestions",
              suggestions,
              "finished_at",
              now()));
    } catch (Exception e) {
      fail(owner, task, "模型调用或字段校验失败，请重新生成");
    }
  }

  private void fail(String owner, Doc task, String reason) {
    db.put(
        KIND,
        owner,
        task.s("task_id"),
        task.with("status", "failed", "error", reason, "finished_at", now()));
  }

  static List<Doc> validate(Doc fields, String answer) {
    if (answer == null || answer.length() > 16000) throw Fault.bad("模型响应");
    var parsed = parse(answer);
    if (!(parsed.get("suggestions") instanceof List<?> list)
        || list.size() > LABELS.size() + fields.rows("template").size())
      throw Fault.bad("suggestions");
    var result = new ArrayList<Doc>();
    var seen = new HashSet<String>();
    var sources =
        new ArrayList<>(
            fields.values().stream()
                .filter(String.class::isInstance)
                .map(String.class::cast)
                .toList());
    fields.obj("attributes").values().forEach(v -> sources.add(v.toString()));
    for (var suggestion : parsed.rows("suggestions")) {
      String field = suggestion.need("field"),
          evidence = suggestion.need("evidence"),
          text = suggestion.need("suggested");
      String label = LABELS.get(field), current = fields.s(field);
      int max;
      if (field.startsWith("attribute:")) {
        String name = field.substring("attribute:".length());
        var rule =
            fields.rows("template").stream()
                .filter(r -> r.s("name").equals(name))
                .findFirst()
                .orElseThrow(() -> Fault.bad("属性名"));
        CategoryAdmin.validate(d("attributes", List.of(rule)), d(name, text));
        label = name;
        current = fields.obj("attributes").s(name);
        max = 500;
      } else
        max =
            switch (field) {
              case "title" -> 60;
              case "subtitle" -> 40;
              case "description" -> 2000;
              default -> throw Fault.bad("建议字段");
            };
      if (!seen.add(field)
          || text.length() > max
          || sources.stream().noneMatch(s -> s.contains(evidence))) throw Fault.bad("建议依据");
      if (!text.equals(current))
        result.add(
            d(
                "field",
                field,
                "label",
                label,
                "current",
                current,
                "suggested",
                text,
                "evidence",
                evidence));
    }
    return result;
  }
}
