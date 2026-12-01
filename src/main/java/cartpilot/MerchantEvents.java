package cartpilot;

import static cartpilot.Doc.*;

import java.io.IOException;
import java.util.*;
import java.util.concurrent.ConcurrentHashMap;
import org.springframework.context.event.ContextClosedEvent;
import org.springframework.context.event.EventListener;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.servlet.mvc.method.annotation.SseEmitter;

@RestController
class MerchantEvents {
  private final Store db;
  private final Sessions sessions;
  private final Map<String, Set<Feed>> feeds = new ConcurrentHashMap<>();
  private static final int RETAINED = 512;

  MerchantEvents(Store db, Sessions sessions) {
    this.db = db;
    this.sessions = sessions;
  }

  private static String key(long seq) {
    return String.format(Locale.ROOT, "%019d", seq);
  }

  static long latest(Store db, String shop) {
    return db.find("shop-event-head", shop, "last").map(d -> Long.parseLong(d.s("seq"))).orElse(0L);
  }

  // 与付款或售后在同一个数据库事务中写入，重复请求读取原回执。
  static void append(Store db, String shop, String type, String ref) {
    long seq = Math.incrementExact(latest(db, shop));
    var event =
        d(
            "seq",
            seq,
            "type",
            type,
            "ref",
            ref,
            "time",
            now(),
            "title",
            type.equals("new_order") ? "有新订单待发货" : "有新售后待处理");
    db.put("shop-event", shop, key(seq), event);
    db.put("shop-event-head", shop, "last", d("seq", seq));
    if (seq > RETAINED) db.del("shop-event", shop, key(seq - RETAINED));
  }

  private static final class Feed {
    final SseEmitter emitter = new SseEmitter(1800000L);
    final String token;
    long cursor;
    long lastSent;

    Feed(String token, long cursor) {
      this.token = token;
      this.cursor = cursor;
    }

    void send(long id, Doc value) throws IOException {
      emitter.send(SseEmitter.event().id(String.valueOf(id)).name(value.s("type")).data(value));
      cursor = id;
      lastSent = System.currentTimeMillis();
    }
  }

  @GetMapping(value = "/api/merchant/v1/events", produces = "text/event-stream")
  SseEmitter connect(
      @RequestAttribute String owner,
      @RequestHeader("Authorization") String auth,
      @RequestHeader(value = "Last-Event-ID", required = false) Long last)
      throws IOException {
    long head = latest(db, owner);
    if (last != null && (last < 0 || last > head)) throw Fault.bad("Last-Event-ID");
    long start = last == null ? head : Math.max(last, head - RETAINED);
    var feed = new Feed(auth.substring(7), start);
    synchronized (feed) {
      feeds.compute(
          owner,
          (k, v) -> {
            if (v == null) v = ConcurrentHashMap.newKeySet();
            if (v.size() >= 16) throw new Fault(429, "STREAM_LIMIT", "打开的通知页过多");
            v.add(feed);
            return v;
          });
      Runnable remove = () -> remove(owner, feed);
      feed.emitter.onCompletion(remove);
      feed.emitter.onTimeout(remove);
      feed.emitter.onError(e -> remove.run());
      try {
        feed.send(start, d("type", "ready", "resync", last != null && start != last));
      } catch (IOException | RuntimeException e) {
        remove.run();
        throw e;
      }
    }
    return feed.emitter;
  }

  void remove(String shop, Feed feed) {
    feeds.computeIfPresent(
        shop,
        (k, v) -> {
          v.remove(feed);
          return v.isEmpty() ? null : v;
        });
  }

  @Scheduled(fixedDelay = 1500)
  void publish() {
    feeds.forEach(
        (shop, group) -> {
          long head = latest(db, shop);
          for (var feed : group)
            synchronized (feed) {
              try {
                var session = sessions.access("merchant", feed.token);
                String actor = session.s("owner");
                String role =
                    actor.equals(shop) ? "owner" : db.one("team-member", shop, actor).s("role");
                if (!actor.equals(shop) && !shop.equals(session.s("shop"))) throw Auth.denied();
                if (db.find("shop", "catalog", shop)
                    .map(s -> s.s("status").equals("frozen"))
                    .orElse(false)) throw Auth.denied();
                var permissions = MerchantTeam.permissions(role);
                if (feed.cursor < head - RETAINED)
                  feed.send(head - RETAINED, d("type", "ready", "resync", true));
                if (feed.cursor < head) {
                  var events =
                      db.sql.query(
                          "select payload from records where kind='shop-event' and owner=? and id>?"
                              + " order by id limit 32",
                          (rs, i) -> parse(rs.getString(1)),
                          shop,
                          key(feed.cursor));
                  for (var event : events) {
                    long seq = Long.parseLong(event.s("seq"));
                    String permission =
                        event.s("type").equals("new_order") ? "orders.view" : "aftersale.view";
                    if (permissions.contains(permission)) feed.send(seq, event);
                    else feed.cursor = seq;
                  }
                }
                if (System.currentTimeMillis() - feed.lastSent >= 15000) {
                  feed.emitter.send(SseEmitter.event().comment("heartbeat"));
                  feed.lastSent = System.currentTimeMillis();
                }
              } catch (Fault | IOException | IllegalStateException e) {
                remove(shop, feed);
                feed.emitter.complete();
              }
            }
        });
  }

  @EventListener(ContextClosedEvent.class)
  void close() {
    feeds.values().forEach(group -> group.forEach(f -> f.emitter.complete()));
    feeds.clear();
  }
}
