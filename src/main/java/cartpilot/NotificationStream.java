package cartpilot;

import static cartpilot.Doc.*;

import java.io.IOException;
import java.time.Instant;
import java.util.*;
import java.util.concurrent.*;
import org.springframework.context.event.ContextClosedEvent;
import org.springframework.context.event.EventListener;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;

@RestController
class NotificationStream {
  private final Store db;
  private final Sessions sessions;
  private final Map<String, Set<Subscriber>> subscribers = new ConcurrentHashMap<>();

  private static final class Subscriber {
    final SseEmitter emitter = new SseEmitter(1800000L);
    final String credential;
    long seq, lastSent;
    Doc previous;

    Subscriber(String credential, long seq) {
      this.credential = credential;
      this.seq = seq;
    }

    synchronized void send(Doc counts) throws IOException {
      long time = System.currentTimeMillis();
      if (!counts.equals(previous)) {
        emitter.send(SseEmitter.event().id(Long.toString(++seq)).name("counts").data(counts));
        previous = counts;
        lastSent = time;
      } else if (time - lastSent >= 15000) {
        emitter.send(SseEmitter.event().comment("heartbeat"));
        lastSent = time;
      }
    }
  }

  NotificationStream(Store db, Sessions sessions) {
    this.db = db;
    this.sessions = sessions;
  }

  Doc counts(String owner) {
    long unread =
        db.list("message", owner).stream().filter(m -> !Boolean.TRUE.equals(m.get("read"))).count();
    long pending =
        db.list("proposal", owner).stream()
            .filter(
                p ->
                    p.s("status").equals("pending")
                        && Instant.parse(p.s("expires_at")).isAfter(Instant.now()))
            .count();
    return d("type", "counts", "unread_messages", unread, "pending_proposals", pending);
  }

  @GetMapping(value = "/api/buyer/v1/events", produces = "text/event-stream")
  SseEmitter stream(
      @RequestAttribute String owner,
      @RequestHeader("Authorization") String auth,
      @RequestHeader(name = "Last-Event-ID", defaultValue = "0") long last)
      throws IOException {
    if (last < 0 || last > Long.MAX_VALUE / 2) throw Fault.bad("Last-Event-ID");
    var sub = new Subscriber(auth.substring(7), last);
    subscribers.compute(
        owner,
        (k, v) -> {
          if (v == null) v = ConcurrentHashMap.newKeySet();
          if (v.size() >= 10) throw new Fault(429, "STREAM_LIMIT", "打开的通知页过多");
          v.add(sub);
          return v;
        });
    Runnable remove = () -> remove(owner, sub);
    sub.emitter.onCompletion(remove);
    sub.emitter.onTimeout(remove);
    sub.emitter.onError(e -> remove.run());
    try {
      sub.send(counts(owner));
    } catch (RuntimeException | IOException e) {
      remove.run();
      throw e;
    }
    return sub.emitter;
  }

  void remove(String owner, Subscriber sub) {
    subscribers.computeIfPresent(
        owner,
        (k, v) -> {
          v.remove(sub);
          return v.isEmpty() ? null : v;
        });
  }

  @Scheduled(fixedDelay = 2000)
  void publish() {
    subscribers.forEach(
        (owner, list) -> {
          Doc snapshot = counts(owner);
          for (var sub : list) {
            try {
              sessions.access("buyer", sub.credential);
              sub.send(snapshot);
            } catch (Fault | IOException | IllegalStateException e) {
              remove(owner, sub);
              sub.emitter.complete();
            }
          }
        });
  }

  @EventListener(ContextClosedEvent.class)
  void close() {
    subscribers.values().forEach(group -> group.forEach(s -> s.emitter.complete()));
    subscribers.clear();
  }
}
