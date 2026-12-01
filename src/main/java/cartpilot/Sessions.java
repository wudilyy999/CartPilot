package cartpilot;

import static cartpilot.Doc.*;

import java.nio.charset.StandardCharsets;
import java.security.*;
import java.time.Instant;
import java.util.*;
import org.springframework.stereotype.Component;

@Component
class Sessions {
  final Store db;

  Sessions(Store db) {
    this.db = db;
  }

  private static String fingerprint(String raw) {
    try {
      return HexFormat.of()
          .formatHex(
              MessageDigest.getInstance("SHA-512").digest(raw.getBytes(StandardCharsets.UTF_8)));
    } catch (NoSuchAlgorithmException ex) {
      throw new IllegalStateException(ex);
    }
  }

  static String devices(String side) {
    return "device-" + side;
  }

  Doc create(String side, String owner, String device) {
    return create(side, owner, device, "");
  }

  Doc create(String side, String owner, String device, String shop) {
    return db.write(
        () -> {
          var current = db.list(devices(side), owner);
          if (current.size() >= 10) {
            var oldest =
                current.stream().min(Comparator.comparing(s -> s.s("created_at"))).orElseThrow();
            revoke(side, owner, oldest.s("id"));
          }
          return issue(
              side,
              owner,
              d(
                  "id",
                  id(),
                  "shop",
                  shop,
                  "device",
                  device.isBlank() ? "浏览器" : device.substring(0, Math.min(device.length(), 80)),
                  "created_at",
                  now(),
                  "refresh_until",
                  Instant.now().plusSeconds(7 * 86400L).toString()));
        });
  }

  private Doc issue(String side, String owner, Doc session) {
    String a = id() + id(), r = id() + id(), access = fingerprint(a), refresh = fingerprint(r);
    var until = Instant.now().plusSeconds(3600).toString();
    String sid = session.s("id");
    db.put(
        "access",
        side,
        access,
        d("owner", owner, "sid", sid, "expires", until, "shop", session.s("shop")));
    db.put(
        "refresh",
        side,
        refresh,
        d("owner", owner, "sid", sid, "expires", session.s("refresh_until")));
    db.put(
        devices(side),
        owner,
        sid,
        session.with("access", access, "refresh", refresh, "last_active_at", now()));
    return d("access_token", a, "refresh_token", r, "expires_in", 3600);
  }

  Doc access(String side, String token) {
    var s =
        db.find("access", side, fingerprint(token))
            .or(() -> db.find("token", side, token))
            .orElseThrow(Auth::denied);
    if (!Instant.parse(s.s("expires")).isAfter(Instant.now())) throw Auth.denied();
    return s;
  }

  Doc refresh(String side, String raw) {
    if (raw.length() > 140) throw Auth.denied();
    String fp = fingerprint(raw);
    var result =
        db.write(
            () -> {
              var ref = db.find("refresh", side, fp);
              if (ref.isEmpty()) return null;
              var old = ref.get();
              String who = old.s("owner"), sid = old.s("sid");
              var device = db.find(devices(side), who, sid);
              if (device.isEmpty()) return null;
              var s = device.get();
              if (!s.s("refresh").equals(fp)
                  || !Instant.parse(old.s("expires")).isAfter(Instant.now())) {
                revoke(side, who, sid);
                return null;
              }
              db.del("access", side, s.s("access"));
              return issue(side, who, s);
            });
    if (result == null) throw Auth.denied();
    return result;
  }

  void revoke(String side, String owner, String sid) {
    var s = db.one(devices(side), owner, sid);
    db.del("access", side, s.s("access"));
    db.del("refresh", side, s.s("refresh"));
    db.del(devices(side), owner, sid);
  }

  void revokeOthers(String side, String owner, String keep) {
    for (var device : db.list(devices(side), owner))
      if (!keep.equals(device.s("id"))) revoke(side, owner, device.s("id"));
    var legacy =
        db.sql.query(
            "select id,payload from records where kind='token' and owner=?",
            (r, i) -> Map.entry(r.getString(1), parse(r.getString(2))),
            side);
    for (var entry : legacy)
      if (entry.getValue().s("owner").equals(owner)) db.del("token", side, entry.getKey());
  }

  Doc list(String side, String owner, String current) {
    return items(
        db.list(devices(side), owner).stream()
            .filter(s -> Instant.parse(s.s("refresh_until")).isAfter(Instant.now()))
            .map(
                s ->
                    d(
                        "id",
                        s.s("id"),
                        "device",
                        s.s("device"),
                        "location",
                        "",
                        "last_active_at",
                        s.s("last_active_at"),
                        "current",
                        s.s("id").equals(current)))
            .toList());
  }
}
