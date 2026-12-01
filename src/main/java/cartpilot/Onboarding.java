package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class Onboarding {
  final Store db;
  final Catalog catalog;
  final Images images;
  final MerchantTeam team;

  Onboarding(Store db, Catalog catalog, Images images, MerchantTeam team) {
    this.db = db;
    this.catalog = catalog;
    this.images = images;
    this.team = team;
  }

  @PostMapping("/api/admin/v1/merchants/accounts")
  Doc provision(@RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    String account = b.need("account");
    if (!account.matches("[a-zA-Z0-9_-]{3,48}") || account.equals("merchant"))
      throw Fault.bad("account");
    String name = Shipping.text(b, "name", 40), password = b.need("password");
    if (key.isBlank() || key.length() > 128) throw Fault.bad("Idempotency-Key");
    return db.write(
        () -> {
          var previous = db.find("merchant-account", "platform", account);
          if (previous.isPresent()) {
            var old = previous.get();
            if (!key.equals(old.s("request_key"))
                || !name.equals(old.s("name"))
                || !Credentials.matches(password, old.obj("password")))
              throw Fault.conflict("账号已存在");
            return d("account", account, "staff_id", old.s("id"));
          }
          String staff = "applicant-" + id();
          var row =
              d(
                  "id",
                  staff,
                  "account",
                  account,
                  "name",
                  name,
                  "password",
                  Credentials.password(password),
                  "request_key",
                  key);
          db.put("merchant-account", "platform", account, row);
          db.put("merchant-staff", "platform", staff, d("account", account, "name", name));
          return d("account", account, "staff_id", staff);
        });
  }

  String applicant(String owner) {
    return db.find("shop-owner", "platform", owner).map(r -> r.s("applicant")).orElse(owner);
  }

  @GetMapping("/api/merchant/v1/me/staff")
  Doc staff(@RequestAttribute String owner) {
    if (owner.startsWith("team-")) return team.staffView(owner);
    String applicant = applicant(owner);
    String name =
        db.find("merchant-staff", "platform", applicant).map(r -> r.s("name")).orElse("店主");
    var shops = new ArrayList<Doc>();
    if (owner.equals("s-voyage")) shops.add(catalog.shop(owner).with("role", "owner"));
    else
      db.find("membership", "platform", applicant)
          .ifPresent(m -> shops.add(catalog.shop(m.s("shop_id")).with("role", "owner")));
    return d("id", applicant, "name", name, "shops", shops);
  }

  @GetMapping("/api/merchant/v1/onboarding/applications/current")
  Doc current(@RequestAttribute String owner) {
    var index = db.find("application-index", "platform", applicant(owner));
    return d(
        "application", index.map(i -> db.one("application", "platform", i.s("id"))).orElse(null));
  }

  private Doc mine(String owner, String id) {
    var a = db.one("application", "platform", id);
    if (!a.s("applicant").equals(applicant(owner))) throw Fault.missing();
    return a;
  }

  private void check(Doc a, Doc b) {
    if (a.n("version") != b.n("version")) throw new Fault(412, "VERSION_MISMATCH", "入驻申请已更新");
  }

  private static List<String> ids(Doc b, String field, int max) {
    if (!(b.get(field) instanceof List<?> list) || list.size() > max) throw Fault.bad(field);
    var result = new LinkedHashSet<String>();
    for (var obj : list) {
      if (!(obj instanceof String id) || id.isBlank() || id.length() > 100) throw Fault.bad(field);
      result.add(id);
    }
    return List.copyOf(result);
  }

  private Doc patch(String owner, Doc previous, Doc b) {
    var a = previous.with();
    for (String field :
        List.of(
            "entity_type",
            "entity_name",
            "credit_code",
            "legal_person",
            "contact_name",
            "contact_phone",
            "shop_name")) if (b.containsKey(field)) a.put(field, Shipping.text(b, field, 80));
    if (!Set.of("individual", "company").contains(a.need("entity_type")))
      throw Fault.bad("entity_type");
    if (!a.need("credit_code")
        .toUpperCase(Locale.ROOT)
        .matches("[0-9A-HJ-NPQRTUWXY]{2}[0-9]{6}[0-9A-HJ-NPQRTUWXY]{10}"))
      throw Fault.bad("credit_code");
    a.put("credit_code", a.s("credit_code").toUpperCase(Locale.ROOT));
    for (String f : List.of("entity_name", "legal_person", "contact_name")) a.need(f);
    if (!a.need("contact_phone").matches("1[0-9]{10}")) throw Fault.bad("contact_phone");
    if (b.containsKey("categories")) {
      var cats = ids(b, "categories", 100);
      if (!CategoryAdmin.index(catalog).keySet().containsAll(cats)) throw Fault.bad("categories");
      a.put("categories", cats);
    }
    if (b.containsKey("license_images")) {
      var licenses = ids(b, "license_images", 9);
      for (String key : licenses) if (!images.exists(owner, key, "license")) throw Fault.missing();
      a.put("license_images", licenses);
    }
    return a;
  }

  @PostMapping("/api/merchant/v1/onboarding/applications")
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    if (!owner.startsWith("applicant-")) throw Fault.conflict("已有店铺");
    return db.once(
        owner,
        "onboarding-create",
        key,
        b,
        () -> {
          if (db.find("application-index", "platform", owner).isPresent())
            throw Fault.conflict("已有入驻申请");
          String id = id();
          var a =
              patch(
                  owner,
                  d(
                      "id",
                      id,
                      "applicant",
                      owner,
                      "version",
                      1,
                      "status",
                      "draft",
                      "categories",
                      List.of(),
                      "license_images",
                      List.of(),
                      "shop_name",
                      ""),
                  b);
          db.put("application-index", "platform", owner, d("id", id));
          return db.put("application", "platform", id, a);
        });
  }

  @PutMapping("/api/merchant/v1/onboarding/applications/{id}")
  Doc edit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "onboarding-edit/" + id,
        key,
        b,
        () -> {
          var a = mine(owner, id);
          check(a, b);
          if (!Set.of("draft", "rejected").contains(a.s("status"))) throw Fault.conflict("申请不可修改");
          return db.put(
              "application",
              "platform",
              id,
              patch(owner, a, b).with("version", a.n("version") + 1, "status", "draft"));
        });
  }

  @PostMapping("/api/merchant/v1/onboarding/applications/{id}/submit")
  Doc submit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "onboarding-submit/" + id,
        key,
        b,
        () -> {
          var a = mine(owner, id);
          check(a, b);
          if (!Set.of("draft", "rejected").contains(a.s("status"))) throw Fault.conflict("申请已提交");
          a.need("shop_name");
          if (ids(a, "categories", 100).isEmpty() || ids(a, "license_images", 9).isEmpty())
            throw Fault.bad("类目或资质图片");
          if (db.list("application", "platform").stream()
              .anyMatch(
                  other ->
                      !id.equals(other.s("id"))
                          && a.s("credit_code").equals(other.s("credit_code"))
                          && Set.of("pending_review", "approved").contains(other.s("status"))))
            throw Fault.conflict("统一社会信用代码已使用");
          return db.put(
              "application",
              "platform",
              id,
              a.with(
                  "status",
                  "pending_review",
                  "version",
                  a.n("version") + 1,
                  "submitted_at",
                  now()));
        });
  }

  @GetMapping("/api/admin/v1/merchants/applications")
  Doc queue(
      @RequestParam(defaultValue = "pending_review") String status,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        db.list("application", "platform").stream()
            .filter(
                a ->
                    !a.s("status").equals("draft")
                        && (status.equals("all") || status.equals(a.s("status"))))
            .map(
                a ->
                    d(
                        "id",
                        a.s("id"),
                        "version",
                        a.n("version"),
                        "entity_name",
                        a.s("entity_name"),
                        "entity_type",
                        a.s("entity_type"),
                        "shop_name",
                        a.s("shop_name"),
                        "categories",
                        a.get("categories"),
                        "submitted_at",
                        a.s("submitted_at"),
                        "status",
                        a.s("status"),
                        "risk_flags",
                        List.of()))
            .toList(),
        page,
        size);
  }

  @GetMapping("/api/admin/v1/merchants/applications/{id}")
  Doc detail(@PathVariable String id) {
    var a = db.one("application", "platform", id);
    if (a.s("status").equals("draft")) throw Fault.missing();
    return a;
  }

  @GetMapping("/api/admin/v1/merchants/applications/{id}/licenses/{key}")
  Doc viewLicense(@PathVariable String id, @PathVariable String key, @RequestParam int version) {
    var a = detail(id);
    if (version != a.n("version") || !ids(a, "license_images", 9).contains(key))
      throw Fault.missing();
    return images.licenseView(a.s("applicant"), key);
  }

  @PostMapping("/api/admin/v1/merchants/applications/{id}/decision")
  Doc decide(
      @PathVariable String id, @RequestBody Doc b, @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "onboarding-decide/" + id,
        key,
        b,
        () -> {
          var a = detail(id);
          check(a, b);
          if (!a.s("status").equals("pending_review")) throw Fault.conflict("申请已审结");
          Doc next =
              switch (b.need("decision")) {
                case "reject" -> a.with("status", "rejected", "reject_reason", b.need("reason"));
                case "approve" -> {
                  String plan = b.need("commission_plan_id");
                  if (!plan.equals("1")) throw Fault.bad("commission_plan_id");
                  var cats = ids(b, "category_ids", 100);
                  if (cats.isEmpty() || !ids(a, "categories", 100).containsAll(cats))
                    throw Fault.bad("category_ids");
                  String shop = "shop-" + id();
                  var row =
                      d(
                          "id",
                          shop,
                          "shop_id",
                          shop,
                          "name",
                          a.s("shop_name"),
                          "wordmark",
                          a.s("shop_name"),
                          "intro",
                          "",
                          "rating",
                          0,
                          "followers",
                          0,
                          "status",
                          "active",
                          "opened_at",
                          now(),
                          "application_id",
                          id,
                          "categories",
                          cats,
                          "commission_plan_id",
                          plan);
                  db.put("shop", "catalog", shop, row);
                  db.put("membership", "platform", a.s("applicant"), d("shop_id", shop));
                  db.put("shop-owner", "platform", shop, d("applicant", a.s("applicant")));
                  yield a.with("status", "approved", "shop_id", shop);
                }
                default -> throw Fault.bad("decision");
              };
          return db.put(
              "application",
              "platform",
              id,
              next.with("version", a.n("version") + 1, "decided_at", now()));
        });
  }

  @GetMapping("/api/admin/v1/merchants")
  Doc merchants(
      @RequestParam(defaultValue = "") String q,
      @RequestParam(defaultValue = "") String status,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(
        catalog.allShops().stream()
            .filter(
                s ->
                    (status.isBlank() || status.equals(s.getOrDefault("status", "active")))
                        && (s.s("name").contains(q) || s.s("id").equals(q)))
            .map(s -> shopView(s.s("id")))
            .toList(),
        page,
        size);
  }

  @GetMapping("/api/admin/v1/merchants/{id}")
  Doc shopView(@PathVariable String id) {
    var shop = catalog.shop(id);
    return shop.with(
        "shop_id",
        id,
        "status",
        shop.getOrDefault("status", "active"),
        "application_id",
        shop.s("application_id"),
        "commission_plan_id",
        shop.getOrDefault("commission_plan_id", "1"));
  }

  @PostMapping("/api/admin/v1/merchants/{id}/{action:freeze|unfreeze}")
  Doc freeze(
      @PathVariable String id,
      @PathVariable String action,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        "ops",
        "shop-" + action + "/" + id,
        key,
        b,
        () -> {
          String reason = b.need("reason");
          var shop = shopView(id);
          boolean freeze = action.equals("freeze");
          if (freeze != shop.s("status").equals("active")) throw Fault.conflict("店铺状态已变化");
          return db.put(
              "shop",
              "catalog",
              id,
              shop.with("status", freeze ? "frozen" : "active", "reason", reason));
        });
  }
}
