package cartpilot;

import static cartpilot.Doc.*;

import java.time.Instant;
import java.util.*;
import org.springframework.http.HttpStatus;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/merchant/v1")
class MerchantTeam {
  private static final Set<String> ROLES = Set.of("operator", "service", "finance");
  private static final Map<String, Set<String>> ROLE_PERMISSIONS =
      Map.of(
          "operator",
              Set.of(
                  "products.view",
                  "products.edit",
                  "inventory.view",
                  "inventory.adjust",
                  "marketing.view",
                  "marketing.edit",
                  "data.view",
                  "reviews.view",
                  "reviews.reply",
                  "reviews.appeal",
                  "assistant.use"),
          "service",
              Set.of(
                  "orders.view",
                  "orders.ship",
                  "orders.note",
                  "orders.reveal",
                  "aftersale.view",
                  "aftersale.decide",
                  "reviews.view",
                  "reviews.reply"),
          "finance", Set.of("finance.view", "finance.withdraw"));
  private final Store db;
  private final Catalog catalog;
  private final Sessions sessions;

  MerchantTeam(Store db, Catalog catalog, Sessions sessions) {
    this.db = db;
    this.catalog = catalog;
    this.sessions = sessions;
  }

  static Set<String> permissions(String role) {
    var result = new TreeSet<>(Set.of("dashboard.view", "messages.view"));
    if (role.equals("owner")) {
      ROLE_PERMISSIONS.values().forEach(result::addAll);
      result.addAll(Set.of("shop.manage", "orders.export", "products.off_shelf"));
    } else result.addAll(ROLE_PERMISSIONS.getOrDefault(role, Set.of()));
    return result;
  }

  static String privilege(String path, String method) {
    boolean read = method.equals("GET");
    String root = path.split("/", 2)[0];
    return switch (root) {
      case "me", "dashboard", "categories" -> read ? "dashboard.view" : "shop.manage";
      case "messages", "events" -> "messages.view";
      case "inventory" -> read ? "inventory.view" : "inventory.adjust";
      case "products" ->
          read
              ? "products.view"
              : path.endsWith("/off-shelf") ? "products.off_shelf" : "products.edit";
      case "uploads" -> path.contains("license") ? "shop.manage" : "products.edit";
      case "orders" ->
          path.endsWith("receiver-reveal")
              ? "orders.reveal"
              : path.endsWith("/notes")
                  ? "orders.note"
                  : path.contains("shipment")
                      ? "orders.ship"
                      : read ? "orders.view" : "shop.manage";
      case "aftersales" -> read ? "aftersale.view" : "aftersale.decide";
      case "coupons", "flash-sales" -> read ? "marketing.view" : "marketing.edit";
      case "reviews" ->
          read ? "reviews.view" : path.endsWith("appeal") ? "reviews.appeal" : "reviews.reply";
      case "data" -> "data.view";
      case "finance" ->
          read
              ? "finance.view"
              : path.equals("finance/withdrawals") ? "finance.withdraw" : "shop.manage";
      case "agent" -> path.startsWith("agent/product-drafts") ? "assistant.use" : "shop.manage";
      case "shop" -> read && path.equals("shop/profile") ? "dashboard.view" : "shop.manage";
      default -> "shop.manage";
    };
  }

  Doc membership(String staff, String shop) {
    return db.one("team-member", shop, staff);
  }

  Doc staffView(String staff) {
    var user = db.one("team-index", "platform", staff);
    List<Doc> shops =
        db.sql.query(
            "select owner,payload from records where kind='team-member' and id=? order by owner",
            (rs, i) -> {
              var member = parse(rs.getString(2));
              String shop = rs.getString(1);
              return d("id", shop, "name", catalog.shop(shop).s("name"), "role", member.s("role"));
            },
            staff);
    return d("id", staff, "name", user.s("name"), "shops", shops);
  }

  @GetMapping("/shop/staff")
  Doc list(@RequestAttribute String owner) {
    var rows = new ArrayList<Doc>();
    String principal =
        db.find("shop-owner", "platform", owner).map(r -> r.s("applicant")).orElse(owner);
    rows.add(
        d(
            "id",
            principal,
            "name",
            db.find("merchant-staff", "platform", principal).map(r -> r.s("name")).orElse("店主"),
            "role",
            "owner",
            "phone_masked",
            "",
            "joined_at",
            catalog.shop(owner).s("opened_at")));
    rows.addAll(db.list("team-member", owner));
    return items(rows);
  }

  private static String role(Doc b) {
    String role = b.s("role");
    if (!ROLES.contains(role)) throw Fault.bad("role");
    return role;
  }

  @PostMapping("/shop/staff")
  @ResponseStatus(HttpStatus.CREATED)
  Doc invite(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    String phone = b.s("phone"), name = Shipping.text(b, "name", 20), role = role(b);
    if (!phone.matches("1[0-9]{10}")) throw Fault.bad("phone");
    String code = id() + id();
    var issued = new boolean[1];
    Doc receipt =
        db.once(
            owner,
            "staff-invite",
            key,
            b,
            () -> {
              var account = db.find("merchant-account", "platform", phone);
              String staff;
              if (account.isEmpty()) {
                staff = "team-" + id();
                db.put(
                    "merchant-account",
                    "platform",
                    phone,
                    d(
                        "id",
                        staff,
                        "name",
                        name,
                        "activation",
                        Credentials.password(code),
                        "expires",
                        Instant.now().plusSeconds(86400).toString(),
                        "inviting_shop",
                        owner));
                db.put("team-index", "platform", staff, d("name", name, "account", phone));
                issued[0] = true;
              } else {
                staff = account.get().s("id");
                if (!staff.startsWith("team-")) throw Fault.conflict("该账号已用于店铺入驻");
                if (db.find("team-member", owner, staff).isPresent())
                  throw Fault.conflict("该员工已经加入店铺");
                if (!account.get().containsKey("password")) throw Fault.conflict("账号正在等待原邀请激活");
              }
              return db.put(
                  "team-member",
                  owner,
                  staff,
                  d(
                      "id",
                      staff,
                      "name",
                      name,
                      "phone_masked",
                      phone.substring(0, 3) + "****" + phone.substring(7),
                      "role",
                      role,
                      "joined_at",
                      now()));
            });
    return issued[0] ? receipt.with("activation_code", code) : receipt;
  }

  @PostMapping("/auth/activation")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void activate(@RequestBody Doc b) {
    String phone = b.need("phone"), code = b.need("activation_code"), pass = b.need("password");
    db.write(
        () -> {
          var account = db.find("merchant-account", "platform", phone).orElseThrow(Auth::denied);
          if (!account.s("id").startsWith("team-")
              || !account.containsKey("activation")
              || !Instant.parse(account.s("expires")).isAfter(Instant.now())
              || !Credentials.matches(code, account.obj("activation"))) throw Auth.denied();
          membership(account.s("id"), account.s("inviting_shop"));
          db.put(
              "merchant-account",
              "platform",
              phone,
              d(
                  "id",
                  account.s("id"),
                  "name",
                  account.s("name"),
                  "password",
                  Credentials.password(pass)));
          return null;
        });
  }

  @PutMapping("/shop/staff/{staff}")
  Doc edit(
      @RequestAttribute String owner,
      @PathVariable String staff,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "staff-role/" + staff,
        key,
        b,
        () -> db.put("team-member", owner, staff, membership(staff, owner).with("role", role(b))));
  }

  @DeleteMapping("/shop/staff/{staff}")
  @ResponseStatus(HttpStatus.NO_CONTENT)
  void remove(
      @RequestAttribute String owner,
      @PathVariable String staff,
      @RequestHeader("Idempotency-Key") String key) {
    db.once(
        owner,
        "staff-remove/" + staff,
        key,
        d(),
        () -> {
          membership(staff, owner);
          db.del("team-member", owner, staff);
          for (var device : db.list(Sessions.devices("merchant"), staff))
            if (owner.equals(device.s("shop"))) sessions.revoke("merchant", staff, device.s("id"));
          var phone = db.one("team-index", "platform", staff).s("account");
          var account = db.one("merchant-account", "platform", phone);
          if (account.s("inviting_shop").equals(owner) && !account.containsKey("password")) {
            db.del("merchant-account", "platform", phone);
            db.del("team-index", "platform", staff);
          }
          return d("removed", true);
        });
  }
}
