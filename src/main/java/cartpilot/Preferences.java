package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.tool.Tool;
import io.agentscope.core.tool.ToolParam;
import java.util.*;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/{side:buyer|merchant}/v1/agent/memories")
public class Preferences {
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
            if (!text.contains(content)
                || !text.matches("(?is).*(记住|记下|保存偏好|remember|save my preference).*"))
              throw Fault.bad("需要本轮用户明确授权的偏好原话");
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
