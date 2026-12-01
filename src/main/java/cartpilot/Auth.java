package cartpilot;

import static cartpilot.Doc.*;

import jakarta.servlet.http.*;
import java.nio.charset.StandardCharsets;
import java.security.*;
import java.time.*;
import java.util.*;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.servlet.HandlerInterceptor;
import org.springframework.web.servlet.config.annotation.*;

@RestController
class Auth implements WebMvcConfigurer, HandlerInterceptor {
  final Store db;
  final Sessions sessions;
  final MerchantTeam team;
  final AdminAccess adminAccess;
  final FlashRisk risk;
  final boolean demo;
  final String merchantPass, adminPass;

  @Value("${CARTPILOT_ADMIN_TOTP_SECRET:}")
  String adminSecret;

  private final SecureRandom random = new SecureRandom();

  Auth(
      Store db,
      Sessions sessions,
      MerchantTeam team,
      AdminAccess adminAccess,
      FlashRisk risk,
      @Value("${CARTPILOT_DEV_SMS:false}") boolean demo,
      @Value("${CARTPILOT_MERCHANT_PASSWORD:}") String merchant,
      @Value("${CARTPILOT_ADMIN_PASSWORD:}") String admin) {
    this.db = db;
    this.sessions = sessions;
    this.team = team;
    this.adminAccess = adminAccess;
    this.risk = risk;
    this.demo = demo;
    this.merchantPass = merchant;
    this.adminPass = admin;
  }

  public void addInterceptors(InterceptorRegistry r) {
    r.addInterceptor(this).addPathPatterns("/api/**");
  }

  public boolean preHandle(HttpServletRequest req, HttpServletResponse res, Object handler) {
    String[] p = req.getRequestURI().split("/", 5);
    if (p.length != 5) throw Fault.missing();
    String side = p[2], path = p[4], method = req.getMethod();
    if ((method.equals("POST")
            && Set.of(
                    "auth/sessions",
                    "auth/sms-codes",
                    "auth/sessions/refresh",
                    "auth/password-resets")
                .contains(path))
        || (method.equals("GET") && path.equals("auth/captcha"))) return true;
    if (side.equals("merchant") && method.equals("POST") && path.equals("auth/activation"))
      return true;
    if (side.equals("merchant")
        && method.equals("GET")
        && path.matches("uploads/objects/[A-Za-z0-9_-]+")) return true;
    String token = Objects.toString(req.getHeader("Authorization"), "");
    boolean publicRead =
        method.equals("GET")
            && path.matches(
                "home(/feed)?|search(/hot|/suggest)?|categories|products/[^/]+(/reviews)?|shops/[^/]+(/products)?|flash-sales|coupons/(available|center)");
    boolean publicProduct =
        method.equals("POST") && path.matches("products/compare|products/[^/]+/views");
    if (side.equals("buyer") && token.isEmpty() && (publicRead || publicProduct)) return true;
    if (!token.startsWith("Bearer ") || token.length() > 140) throw denied();
    var ses = sessions.access(side, token.substring(7));
    req.setAttribute("sid", ses.s("sid"));
    if (Instant.parse(ses.s("expires")).isBefore(Instant.now())) throw denied();
    String owner = ses.s("owner");
    req.setAttribute("actor", owner);
    if (side.equals("buyer")
        && method.equals("POST")
        && path.matches("flash-sales/[^/]+/(tokens|orders)")) {
      String decision = risk.check(owner, ses.s("sid"), req.getRemoteAddr());
      if (decision.equals("BLOCKED")) throw new Fault(403, "FLASH_BLOCKED", "此账号、设备或网络的抢购权限受限");
      if (!decision.equals("OK")) throw new Fault(429, decision, "抢购请求过于频繁，请稍后重试");
    }
    if (side.equals("admin")) {
      String scope = adminAccess.required(method, "/" + path);
      req.setAttribute("permission", scope);
      try {
        adminAccess.enforce(owner, scope);
      } catch (Fault refused) {
        AdminAudit.record(db, req, "权限检查拒绝", false);
        throw refused;
      }
    }
    if (side.equals("merchant")) {
      boolean accountPath =
          path.equals("me/staff")
              || path.equals("auth/sessions/shop")
              || path.equals("auth/sessions/current");
      if (owner.startsWith("team-") && !accountPath) {
        String shop = ses.s("shop");
        if (shop.isBlank()) throw new Fault(403, "SHOP_REQUIRED", "请选择店铺");
        var member =
            db.find("team-member", shop, owner)
                .orElseThrow(() -> new Fault(403, "MEMBERSHIP_REVOKED", "店铺权限已撤销"));
        // 按 Spring 实际分派的模式确定权限，角色每次从成员关系读取。
        String pattern =
            Objects.toString(
                req.getAttribute(
                    org.springframework.web.servlet.HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE),
                "");
        String[] parts = pattern.split("/v1/", 2);
        String role = member.s("role");
        if (parts.length != 2
            || !MerchantTeam.permissions(role).contains(MerchantTeam.privilege(parts[1], method))
            || path.endsWith("/off-shelf")
            || path.contains("/license")) throw new Fault(403, "PERMISSION_DENIED", "当前角色无此权限");
        req.setAttribute("staffRole", role);
        req.setAttribute("staffName", member.s("name"));
        owner = shop;
      }
      if (owner.startsWith("applicant-")
          && !accountPath
          && !path.startsWith("onboarding/")
          && !path.equals("categories")) throw new Fault(403, "SHOP_REQUIRED", "请先完成入驻并选择店铺");
      if (!accountPath
          && db.find("shop", "catalog", owner)
              .map(s -> "frozen".equals(s.s("status")))
              .orElse(false)) throw new Fault(403, "SHOP_FROZEN", "店铺已冻结");
    }
    req.setAttribute("owner", owner);
    return true;
  }

  @Override
  public void afterCompletion(
      HttpServletRequest req, HttpServletResponse res, Object handler, Exception error) {
    boolean success = res.getStatus() < 400 && error == null;
    AdminAudit.record(db, req, success ? "操作完成" : "操作未通过（HTTP " + res.getStatus() + "）", success);
  }

  static Fault denied() {
    return new Fault(401, "CREDENTIALS_INVALID", "请重新登录");
  }

  static boolean equal(String a, String b) {
    return MessageDigest.isEqual(
        a.getBytes(StandardCharsets.UTF_8), b.getBytes(StandardCharsets.UTF_8));
  }

  private String code() {
    return "%06d".formatted(random.nextInt(1_000_000));
  }

  @PostMapping("/api/buyer/v1/auth/sms-codes")
  Doc sms(@RequestBody Doc b) {
    if (!demo) throw new Fault(503, "SMS_UNAVAILABLE", "开发短信未启用");
    var phone = b.need("phone");
    if (!phone.matches("1[0-9]{10}")) throw Fault.bad("phone");
    var scene = b.s("scene");
    if (!Set.of("register", "login", "reset", "bind").contains(scene)) throw Fault.bad("scene");
    return db.write(
        () -> {
          var c = code();
          var last = db.find("sms", scene, phone);
          if (last.isPresent()
              && Instant.parse(last.get().s("sent")).plusSeconds(60).isAfter(Instant.now()))
            throw new Fault(429, "SMS_TOO_FREQUENT", "稍后重试");
          db.put("sms", scene, phone, d("code", c, "sent", now()));
          return d("dev_code", c, "resend_after", 60);
        });
  }

  Doc token(String side, String owner) {
    return sessions.create(side, owner, "浏览器");
  }

  @PostMapping("/api/buyer/v1/auth/sessions")
  Doc buyer(@RequestBody Doc b) {
    var phone = b.need("phone");
    var scene = b.s("scene").equals("register") ? "register" : "login";
    if (!phone.matches("1[0-9]{10}")) throw Fault.bad("phone");
    if (scene.equals("login") && b.s("sms_code").isBlank())
      return passwordLogin(phone, b.s("password"), b.s("device_name"));
    consumeSms(phone, scene, b.need("sms_code"));
    return db.write(
        () -> {
          var existing = db.find("account", "buyer", phone);
          if (scene.equals("register") && existing.isPresent()) throw Fault.conflict("手机号已注册");
          var u =
              existing.orElseGet(
                  () -> {
                    var uid = id();
                    var profile =
                        d(
                            "id",
                            uid,
                            "nickname",
                            "买家",
                            "phone_masked",
                            phone.substring(0, 3) + "****" + phone.substring(7),
                            "member_since",
                            now());
                    db.put("profile", uid, uid, profile);
                    db.put("phone", uid, uid, d("phone", phone));
                    return db.put("account", "buyer", phone, profile);
                  });
          if (scene.equals("register"))
            db.put("password", "buyer", phone, Credentials.password(b.need("password")));
          return sessions.create("buyer", u.s("id"), b.s("device_name")).with("user", u);
        });
  }

  void consumeSms(String phone, String scene, String input) {
    var code =
        db.write(
                () -> {
                  var c = db.find("sms", scene, phone);
                  db.del("sms", scene, phone);
                  return c;
                })
            .orElseThrow(Auth::denied);
    if (!demo
        || !equal(input, code.s("code"))
        || Instant.parse(code.s("sent")).plusSeconds(300).isBefore(Instant.now())) throw denied();
  }

  private Doc passwordLogin(String phone, String password, String device) {
    return guardedLogin(
        "buyer",
        phone,
        () ->
            db.find("password", "buyer", phone)
                .filter(p -> Credentials.matches(password, p))
                .map(
                    p -> {
                      var user = db.one("account", "buyer", phone);
                      return sessions.create("buyer", user.s("id"), device).with("user", user);
                    })
                .orElse(null));
  }

  private Doc guardedLogin(String side, String account, java.util.function.Supplier<Doc> attempt) {
    var result =
        db.write(
            () -> {
              var state = db.find("login-limit", side, account).orElse(d("failures", 0));
              if (state.containsKey("until")) {
                if (Instant.parse(state.s("until")).isAfter(Instant.now()))
                  throw new Fault(429, "ACCOUNT_LOCKED", "请稍后重试");
                state = d("failures", 0);
              }
              var ok = attempt.get();
              if (ok != null) {
                db.del("login-limit", side, account);
                return ok;
              }
              int n = state.n("failures") + 1;
              var next = d("failures", n);
              if (n >= 5) next.put("until", Instant.now().plusSeconds(900).toString());
              db.put("login-limit", side, account, next);
              return null;
            });
    if (result == null) throw denied();
    return result;
  }

  @GetMapping("/api/merchant/v1/auth/captcha")
  Doc captcha() {
    String key = id(), c = code();
    db.put(
        "captcha",
        "merchant",
        key,
        d("code", c, "expires", Instant.now().plusSeconds(120).toString()));
    String svg =
        "<svg xmlns='http://www.w3.org/2000/svg' width='112' height='40'><text x='8' y='27'"
            + " font-size='24'>"
            + c
            + "</text></svg>";
    return d(
        "captcha_id",
        key,
        "image",
        "data:image/svg+xml;base64,"
            + Base64.getEncoder().encodeToString(svg.getBytes(StandardCharsets.UTF_8)));
  }

  @PostMapping("/api/merchant/v1/auth/sessions")
  Doc merchant(@RequestBody Doc b) {
    String key = b.need("captcha_id");
    var c =
        db.write(
                () -> {
                  var old = db.find("captcha", "merchant", key);
                  db.del("captcha", "merchant", key);
                  return old;
                })
            .orElseThrow(Auth::denied);
    if (!equal(b.s("captcha_code"), c.s("code"))
        || Instant.parse(c.s("expires")).isBefore(Instant.now())) throw denied();
    String account = b.need("account");
    return guardedLogin(
        "merchant",
        account,
        () -> {
          String owner, name, shopId;
          if (account.equals("merchant")) {
            if (merchantPass.isBlank() || !equal(b.s("password"), merchantPass)) return null;
            owner = "s-voyage";
            name = "店主";
            shopId = owner;
          } else {
            var found = db.find("merchant-account", "platform", account);
            if (found.isEmpty()
                || !found.get().containsKey("password")
                || !Credentials.matches(b.s("password"), found.get().obj("password"))) return null;
            owner = found.get().s("id");
            name = found.get().s("name");
            if (owner.startsWith("team-")) {
              var identity = team.staffView(owner);
              return d(
                  "session",
                  token("merchant", owner),
                  "staff",
                  d("id", owner, "name", name),
                  "shops",
                  identity.get("shops"));
            }
            shopId = db.find("membership", "platform", owner).map(m -> m.s("shop_id")).orElse("");
          }
          var shops =
              shopId.isEmpty()
                  ? List.of()
                  : List.of(
                      d(
                          "id",
                          shopId,
                          "name",
                          db.find("shop", "catalog", shopId)
                              .map(s -> s.s("name"))
                              .orElse("CartPilot 店铺"),
                          "role",
                          "owner"));
          return d(
              "session",
              token("merchant", owner),
              "staff",
              d("id", owner, "name", name),
              "shops",
              shops);
        });
  }

  @PostMapping("/api/merchant/v1/auth/sessions/shop")
  Doc shop(@RequestAttribute String owner, @RequestBody Doc b) {
    if (owner.startsWith("team-")) {
      String chosen = b.need("shop_id");
      var member = team.membership(owner, chosen);
      if (db.find("shop", "catalog", chosen)
          .map(row -> row.s("status").equals("frozen"))
          .orElse(false)) throw new Fault(403, "SHOP_FROZEN", "店铺已冻结");
      return d(
          "session",
          sessions.create("merchant", owner, "浏览器", chosen),
          "shop_id",
          chosen,
          "role",
          member.s("role"));
    }
    String shop =
        owner.startsWith("applicant-")
            ? db.one("membership", "platform", owner).s("shop_id")
            : owner;
    if (!shop.equals(b.s("shop_id"))) throw Fault.missing();
    if (db.find("shop", "catalog", shop).map(s -> s.s("status").equals("frozen")).orElse(false))
      throw new Fault(403, "SHOP_FROZEN", "店铺已冻结");
    return d("session", token("merchant", shop), "shop_id", shop, "role", "owner");
  }

  @PostMapping("/api/admin/v1/auth/sessions")
  Doc admin(@RequestBody Doc b) {
    String username = b.need("username");
    return guardedLogin(
        "admin",
        username,
        () -> {
          String actor, secret;
          if (username.equals("admin")) {
            if (adminPass.isBlank() || !equal(adminPass, b.s("password"))) return null;
            actor = "ops";
            secret = adminSecret;
          } else {
            var login = db.find("admin-login", "platform", username);
            if (login.isEmpty()
                || !Credentials.matches(b.s("password"), login.get().obj("password"))) return null;
            actor = login.get().s("staff_id");
            secret = login.get().s("totp");
            if (!db.one("admin-staff", "platform", actor).s("status").equals("active")) return null;
          }
          long step = Credentials.totpStep(secret, b.s("totp"), Instant.now());
          long last =
              db.find("otp-counter", "admin", username)
                  .map(v -> Long.parseLong(v.s("step")))
                  .orElse(-1L);
          if (step <= last) return null;
          db.put("otp-counter", "admin", username, d("step", step));
          if (!actor.equals("ops")) {
            var staff = db.one("admin-staff", "platform", actor);
            db.put("admin-staff", "platform", actor, staff.with("last_login_at", now()));
          }
          return token("admin", actor);
        });
  }

  @DeleteMapping("/api/{side:admin|buyer|merchant}/v1/auth/sessions/current")
  void logout(@PathVariable String side, @RequestHeader("Authorization") String header) {
    db.write(
        () -> {
          String raw = header.substring(7);
          var session = sessions.access(side, raw);
          if (session.s("sid").isEmpty()) db.del("token", side, raw);
          else sessions.revoke(side, session.s("owner"), session.s("sid"));
          return true;
        });
  }

  @PostMapping("/api/{side:buyer|admin}/v1/auth/sessions/refresh")
  Doc refresh(@PathVariable String side, @RequestBody Doc b) {
    return sessions.refresh(side, b.need("refresh_token"));
  }

  @GetMapping("/api/buyer/v1/me/profile")
  Doc profile(@RequestAttribute String owner) {
    return db.one("profile", owner, owner);
  }

  @GetMapping("/api/buyer/v1/me/sessions")
  Doc devices(@RequestAttribute String owner, @RequestAttribute String sid) {
    return sessions.list("buyer", owner, sid);
  }

  @DeleteMapping("/api/buyer/v1/me/sessions/{target}")
  void kick(@RequestAttribute String owner, @PathVariable String target) {
    db.write(
        () -> {
          sessions.revoke("buyer", owner, target);
          return true;
        });
  }

  private String phoneFor(String owner) {
    return db.find("phone", owner, owner)
        .map(p -> p.s("phone"))
        .orElseGet(
            () ->
                db
                    .sql
                    .query(
                        "select id,payload from records where kind='account' and owner='buyer'",
                        (r, i) -> Map.entry(r.getString(1), parse(r.getString(2))))
                    .stream()
                    .filter(e -> owner.equals(e.getValue().s("id")))
                    .map(Map.Entry::getKey)
                    .findFirst()
                    .orElseThrow(Fault::missing));
  }

  @PutMapping("/api/buyer/v1/me/password")
  Doc changePassword(
      @RequestAttribute String owner, @RequestAttribute String sid, @RequestBody Doc b) {
    return db.write(
        () -> {
          String phone = phoneFor(owner);
          var old = db.find("password", "buyer", phone).orElseThrow(Auth::denied);
          if (!Credentials.matches(b.s("old_password"), old)) throw denied();
          db.put("password", "buyer", phone, Credentials.password(b.need("new_password")));
          sessions.revokeOthers("buyer", owner, sid);
          return d("signed_out_devices", true);
        });
  }

  @PostMapping("/api/buyer/v1/auth/password-resets")
  @ResponseStatus(org.springframework.http.HttpStatus.NO_CONTENT)
  void reset(@RequestBody Doc b) {
    String phone = b.need("phone");
    var password = Credentials.password(b.need("new_password"));
    consumeSms(phone, "reset", b.need("sms_code"));
    db.write(
        () -> {
          String owner = db.one("account", "buyer", phone).s("id");
          db.put("password", "buyer", phone, password);
          db.del("login-limit", "buyer", phone);
          sessions.revokeOthers("buyer", owner, "");
          return true;
        });
  }

  @PutMapping("/api/buyer/v1/me/phone")
  Doc bind(@RequestAttribute String owner, @RequestAttribute String sid, @RequestBody Doc b) {
    String next = b.need("phone");
    if (!next.matches("1[0-9]{10}")) throw Fault.bad("phone");
    consumeSms(next, "bind", b.need("sms_code"));
    return db.write(
        () -> {
          String old = phoneFor(owner);
          if (db.find("account", "buyer", next).isPresent()) throw Fault.conflict("手机号已绑定");
          var p =
              profile(owner)
                  .with("phone_masked", next.substring(0, 3) + "****" + next.substring(7));
          db.del("account", "buyer", old);
          db.put("account", "buyer", next, p);
          db.find("password", "buyer", old)
              .ifPresent(pass -> db.put("password", "buyer", next, pass));
          db.del("password", "buyer", old);
          db.put("phone", owner, owner, d("phone", next));
          db.put("profile", owner, owner, p);
          sessions.revokeOthers("buyer", owner, sid);
          return p;
        });
  }

  @GetMapping("/health")
  Doc health() {
    return d("service", "CartPilot", "status", "UP");
  }
}
