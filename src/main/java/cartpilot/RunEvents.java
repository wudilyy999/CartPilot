package cartpilot;

import static cartpilot.Doc.*;

import io.agentscope.core.hook.*;
import java.util.concurrent.ConcurrentHashMap;
import reactor.core.publisher.Mono;

/** 将 SDK 的计量和工具事件附加到对应运行，供 SSE 重连和会话回放使用。 */
final class RunEvents implements Hook {
  final Store db;
  final String owner, runId;
  final io.agentscope.core.model.Model model;
  final ConcurrentHashMap<String, Long> startTimes = new ConcurrentHashMap<>();

  RunEvents(Store db, String owner, String runId, io.agentscope.core.model.Model model) {
    this.db = db;
    this.owner = owner;
    this.runId = runId;
    this.model = model;
  }

  public <T extends HookEvent> Mono<T> onEvent(T event) {
    if (event instanceof PreReasoningEvent) {
      db.write(
          () -> {
            var r = db.one("run", owner, runId);
            if (r.s("status").equals("running")) {
              var calls = r.rows("model_calls");
              calls.add(
                  d(
                      "kind",
                      "model",
                      "model",
                      r.s("model"),
                      "status",
                      "running",
                      "time",
                      now(),
                      "tokens_in",
                      null,
                      "tokens_out",
                      null,
                      "cost_micros",
                      null,
                      "latency_ms",
                      null));
              db.put("run", owner, runId, r.with("model_calls", calls));
            }
            return null;
          });
    } else if (event instanceof PostReasoningEvent reasoning) {
      var usage = reasoning.getReasoningMessage().getChatUsage();
      db.write(
          () -> {
            var r = db.one("run", owner, runId);
            var calls = r.rows("model_calls");
            if (r.s("status").equals("running") && !calls.isEmpty()) {
              var call = calls.getLast();
              call.put("status", "succeeded");
              call.put("model", model.getModelName());
              if (usage != null) {
                call.put("tokens_in", usage.getInputTokens());
                call.put("tokens_out", usage.getOutputTokens());
                call.put("latency_ms", Math.round(usage.getTime() * 1000));
                int input =
                    ((Number) r.getOrDefault("tokens_in", 0)).intValue() + usage.getInputTokens();
                int output =
                    ((Number) r.getOrDefault("tokens_out", 0)).intValue() + usage.getOutputTokens();
                r = r.with("tokens_in", input, "tokens_out", output, "tokens", input + output);
              }
              db.put("run", owner, runId, r.with("model_calls", calls));
            }
            return null;
          });
    } else if (event instanceof PreActingEvent e) {
      var tool = e.getToolUse();
      startTimes.put(tool.getId(), System.nanoTime());
      record(
          "tool.started",
          d(
              "id",
              tool.getId(),
              "tool",
              tool.getName(),
              "label",
              tool.getName(),
              "status",
              "running"));
    } else if (event instanceof PostActingEvent e) {
      var tool = e.getToolUse();
      Long start = startTimes.remove(tool.getId());
      var activity =
          d(
              "id",
              tool.getId(),
              "tool",
              tool.getName(),
              "label",
              tool.getName(),
              "status",
              e.getToolResultMsg().getTextContent().startsWith("Error:") ? "failed" : "succeeded");
      if (start != null) activity.put("duration_ms", (System.nanoTime() - start) / 1000000);
      record("tool.finished", activity);
    }
    return Mono.just(event);
  }

  void record(String type, Doc activity) {
    db.write(
        () -> {
          var r = db.one("run", owner, runId);
          if (r.s("status").equals("running")) {
            var events = r.rows("events");
            events.add(
                d("type", type, "at", now(), "message_id", r.s("message_id"), "tool", activity));
            db.put("run", owner, runId, r.with("events", events));
          }
          return true;
        });
  }
}
