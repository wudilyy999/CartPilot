package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ai/switches")
class AiSwitches {
  private static final Map<String, String> LABELS =
      Map.of(
          "buyer_chat",
          "买家购物助手",
          "merchant_chat",
          "商家经营助手",
          "product_enrich",
          "商品智能补全",
          "evaluation",
          "模型评测");
  private final Store db;

  AiSwitches(Store db) {
    this.db = db;
  }

  static boolean enabled(Store db, String scene) {
    return db.find("ai-switch", "platform", scene)
        .map(row -> Boolean.TRUE.equals(row.get("enabled")))
        .orElse(true);
  }

  static void requireEnabled(Store db, String scene) {
    if (!enabled(db, scene)) throw new Fault(503, "SCENE_DISABLED", "运营已暂停此功能的新模型调用");
  }

  private Doc view(String scene) {
    return db.find("ai-switch", "platform", scene)
        .orElseGet(
            () ->
                d(
                    "key",
                    scene,
                    "label",
                    LABELS.get(scene),
                    "description",
                    "控制此场景的新模型调用",
                    "enabled",
                    true,
                    "auto",
                    false,
                    "updated_by",
                    "默认配置",
                    "updated_at",
                    null));
  }

  @GetMapping
  Doc list() {
    return items(ModelRoutes.SCENES.stream().map(this::view).toList());
  }

  @PutMapping("/{scene}")
  Doc change(
      @RequestAttribute String owner,
      @PathVariable String scene,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    if (!LABELS.containsKey(scene)) throw Fault.missing();
    if (!(body.get("enabled") instanceof Boolean enabled)) throw Fault.bad("enabled");
    String reason = Shipping.text(body, "reason", 500);
    return db.once(
        owner,
        "ai-switch/" + scene,
        key,
        body,
        () ->
            db.put(
                "ai-switch",
                "platform",
                scene,
                view(scene)
                    .with(
                        "enabled",
                        enabled,
                        "updated_by",
                        owner,
                        "updated_at",
                        now(),
                        "reason",
                        reason)));
  }
}
