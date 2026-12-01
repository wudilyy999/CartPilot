package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.tool.Tool;
import io.agentscope.core.tool.ToolParam;
import java.util.*;
import java.util.regex.Pattern;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/{side:buyer|merchant}/v1/agent/memories")
public class Preferences {
  // 只接受直接授权保存的一条原话，拒绝从提问、引用或多条指令里摘取片段。
  private static final Pattern DIRECTIVE =
      Pattern.compile(
          "^(?:(?:请\\s*)?(?:帮我\\s*)?(?:记住|记下|保存偏好)|(?:please\\s+)?(?:remember\\b(?:\\s+that\\b)?|save"
              + " my preference\\b))\\s*[:：,，]?\\s*",
          Pattern.CASE_INSENSITIVE);
  private static final Pattern WITHDRAWAL =
      Pattern.compile(
          "(?:别|不要|不能|不用|不必|禁止).{0,5}(?:记住|记下|保存|记录)|(?:别|不要)存|取消保存|撤回授权|do(?:n't|n’t|"
              + " not)\\s+(?:save|remember|store)|forget (?:it|this)",
          Pattern.CASE_INSENSITIVE);
  private static final Pattern PRIVATE_DATA =
      Pattern.compile(
          "[\\w.+-]+@[\\w.-]+\\.[A-Za-z]{2,}|(?:\\d[ -]?){11,}|身份证|银行卡|信用卡号|收货地址|支付密码|验证码");

  static boolean authorized(String text, String quote) {
    var normalized = text.strip();
    var command = DIRECTIVE.matcher(normalized);
    if (!command.find()
        || WITHDRAWAL.matcher(normalized).find()
        || PRIVATE_DATA.matcher(quote).find()) return false;
    String preference =
        normalized.substring(command.end()).strip().replaceFirst("[。.!！]$", "").strip();
    if (preference.isEmpty() || preference.matches("(?s).*[。！？!?；;\\r\\n].*")) return false;
    return preference.equals(quote) || normalized.substring(command.end()).strip().equals(quote);
  }

  private final Store db;

  Preferences(Store db) {
    this.db = db;
  }

  List<Doc> newest(String owner, int limit) {
    return db.list("preference", owner).stream()
        .sorted(Comparator.comparing((Doc p) -> p.s("created_at")).reversed())
        .limit(limit)
        .toList();
  }

  @GetMapping
  Doc list(@RequestAttribute String owner) {
    return items(newest(owner, 50));
  }

  @DeleteMapping("/{id}")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void forget(@RequestAttribute String owner, @PathVariable String id) {
    db.write(
        () -> {
          db.one("preference", owner, id);
          db.del("preference", owner, id);
          return true;
        });
  }

  public class PreferenceTool {
    private final String owner, runId;

    PreferenceTool(String owner, String runId) {
      this.owner = owner;
      this.runId = runId;
    }

    @Tool(description = "仅在买家或商家明确要求记住购物或经营偏好时保存本轮原话。勿保存身份、联系方式、地址或支付信息。")
    public String remember_preference(
        @ToolParam(name = "quote", description = "本轮用户原话中的完整偏好，2 至 160 字") String quote) {
      String content = quote == null ? "" : quote.strip();
      if (content.length() < 2 || content.length() > 160) throw Fault.bad("quote");
      return db.write(
          () -> {
            var run = db.one("run", owner, runId);
            if (!run.s("status").equals("running")) throw Fault.conflict("运行已结束");
            var text =
                db.one("conversation", owner, run.s("conversation_id")).rows("messages").stream()
                    .filter(
                        m ->
                            m.s("id").equals(run.s("user_message_id"))
                                && m.s("role").equals("user"))
                    .map(m -> m.s("content"))
                    .findFirst()
                    .orElseThrow(Fault::missing);
            if (!authorized(text, content)) throw Fault.bad("需要本轮用户明确授权的偏好原话");
            var all = newest(owner, 50);
            var same = all.stream().filter(p -> p.s("content").equals(content)).findFirst();
            if (same.isPresent()) return json(same.get());
            if (all.size() >= 50) throw Fault.conflict("偏好记录已满");
            String id = id();
            return json(
                db.put(
                    "preference",
                    owner,
                    id,
                    d(
                        "id",
                        id,
                        "content",
                        content,
                        "created_at",
                        now(),
                        "conversation_id",
                        run.s("conversation_id"),
                        "source_message_id",
                        run.s("user_message_id"))));
          });
    }
  }
}
