package cartpilot;

import static cartpilot.Doc.*;

import java.io.*;
import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.util.*;
import org.springframework.core.io.ClassPathResource;
import org.springframework.http.server.PathContainer;
import org.springframework.web.bind.annotation.*;
import org.springframework.web.util.pattern.*;

@RestController
@RequestMapping("/api/admin/v1")
class AdminAccess {
  record Rule(String method, PathPattern path, String permission) {}

  final Store db;
  final Sessions sessions;
  final List<Rule> rules = new ArrayList<>();
  final SortedSet<String> known = new TreeSet<>();
  private final SecureRandom random = new SecureRandom();

  AdminAccess(Store db, Sessions sessions) throws IOException {
    this.db = db;
    this.sessions = sessions;
    try (var reader =
        new BufferedReader(
            new InputStreamReader(
                new ClassPathResource("admin-permissions.tsv").getInputStream(),
                StandardCharsets.UTF_8))) {
      for (String line : reader.lines().filter(l -> !l.startsWith("#") && !l.isBlank()).toList()) {
        String[] fields = line.split("\t");
        rules.add(
            new Rule(fields[0], PathPatternParser.defaultInstance.parse(fields[1]), fields[2]));
        if (!fields[2].startsWith("auth:") && !fields[2].startsWith("@")) known.add(fields[2]);
      }
    }
    rules.sort(Comparator.comparing(Rule::path, PathPattern.SPECIFICITY_COMPARATOR));
  }

  String required(String method, String path) {
    var route = PathContainer.parsePath(path);
    return rules.stream()
        .filter(r -> r.method.equals(method) && r.path.matches(route))
        .map(Rule::permission)
        .findFirst()
        .orElse("@root");
  }

  static Fault denied() {
    return new Fault(403, "PERMISSION_DENIED", "当前运营账号无此权限");
  }

  static List<String> strings(Doc row, String key) {
    if (!(row.get(key) instanceof List<?> list)
        || list.size() > 128
        || list.stream().anyMatch(v -> !(v instanceof String))) throw Fault.bad(key);
    return list.stream().map(String.class::cast).distinct().toList();
  }

  Set<String> grants(String actor) {
    if (actor.equals("ops")) return known;
    var staff = db.find("admin-staff", "platform", actor).orElseThrow(AdminAccess::denied);
    if (!staff.s("status").equals("active")) throw denied();
    var result = new TreeSet<String>();
    for (String id : strings(staff, "role_ids"))
      result.addAll(strings(db.one("admin-role", "platform", id), "permissions"));
    return result;
  }

  void enforce(String actor, String permission) {
    if (actor.equals("ops")) return;
    var access = grants(actor);
    if (!Set.of("@self", "auth:logout").contains(permission) && !access.contains(permission))
      throw denied();
  }

  @GetMapping("/me")
  Doc me(@RequestAttribute String owner) {
    var user =
        owner.equals("ops")
            ? d("id", "ops", "name", "CartPilot", "title", "运营管理员")
            : db.one("admin-staff", "platform", owner);
    return d(
        "staff",
        d("id", user.s("id"), "name", user.s("name"), "title", user.s("title")),
        "permissions",
        grants(owner));
  }

  @GetMapping("/system/permissions")
  Doc permissions() {
    var groups = new TreeMap<String, List<Doc>>();
    for (String permission : known) {
      String group = permission.split(":", 2)[0];
      groups
          .computeIfAbsent(group, k -> new ArrayList<>())
          .add(d("key", permission, "label", permission));
    }
    return items(
        groups.entrySet().stream()
            .map(e -> d("key", e.getKey(), "label", e.getKey(), "children", e.getValue()))
            .toList());
  }

  @GetMapping("/system/roles")
  Doc roles() {
    var rows = new ArrayList<Doc>();
    rows.add(
        d(
            "id",
            "role-super",
            "name",
            "平台管理员",
            "description",
            "本机配置的管理员账号",
            "permissions",
            known,
            "staff_count",
            1));
    var counts = new HashMap<String, Integer>();
    for (var staff : db.list("admin-staff", "platform"))
      for (String id : strings(staff, "role_ids")) counts.merge(id, 1, Integer::sum);
    for (var role : db.list("admin-role", "platform"))
      rows.add(role.with("staff_count", counts.getOrDefault(role.s("id"), 0)));
    return items(rows);
  }

  @PostMapping("/system/roles")
  Doc createRole(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return saveRole(owner, null, body, key);
  }

  @PutMapping("/system/roles/{id}")
  Doc updateRole(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return saveRole(owner, id, body, key);
  }

  private Doc saveRole(String actor, String specified, Doc body, String key) {
    if ("role-super".equals(specified)) throw denied();
    var permissions = strings(body, "permissions");
    String name = Shipping.text(body, "name", 20);
    if (permissions.isEmpty()
        || !known.containsAll(permissions)
        || body.s("description").length() > 100) throw Fault.bad("角色");
    return db.once(
        actor,
        "admin-role/" + specified,
        key,
        body,
        () -> {
          var allowed = grants(actor);
          if (!allowed.containsAll(permissions)) throw denied();
          if (specified != null
              && !allowed.containsAll(
                  strings(db.one("admin-role", "platform", specified), "permissions")))
            throw denied();
          for (var role : db.list("admin-role", "platform"))
            if (!role.s("id").equals(specified) && role.s("name").equals(name))
              throw Fault.conflict("角色名称重复");
          String id = specified == null ? id() : specified;
          var saved =
              db.put(
                  "admin-role",
                  "platform",
                  id,
                  d(
                      "id",
                      id,
                      "name",
                      name,
                      "description",
                      body.s("description"),
                      "permissions",
                      permissions));
          for (var staff : db.list("admin-staff", "platform"))
            if (strings(staff, "role_ids").contains(id))
              sessions.revokeOthers("admin", staff.s("id"), "");
          return saved;
        });
  }

  @GetMapping("/system/staff")
  Doc staff() {
    var roles = roles().rows("items");
    var names = new HashMap<String, String>();
    roles.forEach(r -> names.put(r.s("id"), r.s("name")));
    var staff = new ArrayList<Doc>();
    staff.add(
        d(
            "id",
            "ops",
            "username",
            "admin",
            "name",
            "CartPilot",
            "title",
            "管理员",
            "status",
            "active",
            "role_ids",
            List.of("role-super"),
            "roles",
            List.of("平台管理员")));
    for (var member : db.list("admin-staff", "platform"))
      staff.add(
          member.with("roles", strings(member, "role_ids").stream().map(names::get).toList()));
    return items(staff)
        .with("roles", roles.stream().filter(r -> !r.s("id").equals("role-super")).toList());
  }

  List<String> assigned(String actor, Doc body) {
    var ids = strings(body, "role_ids");
    if (ids.isEmpty() || ids.size() > 20) throw Fault.bad("role_ids");
    var allowed = grants(actor);
    for (String id : ids)
      if (!allowed.containsAll(strings(db.one("admin-role", "platform", id), "permissions")))
        throw denied();
    return ids;
  }

  private String totpSecret() {
    String alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
    var result = new StringBuilder(32);
    for (int i = 0; i < 32; i++) result.append(alphabet.charAt(random.nextInt(32)));
    return result.toString();
  }

  @PostMapping("/system/staff")
  Doc createStaff(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String username = body.need("username"), name = Shipping.text(body, "name", 20);
    if (!username.matches("[a-z][a-z0-9_.-]{2,31}")
        || username.equals("admin")
        || body.s("title").length() > 20) throw Fault.bad("账号或职位");
    var first = new boolean[1];
    String pass = id(), secret = totpSecret();
    var result =
        db.once(
            owner,
            "admin-create",
            key,
            body,
            () -> {
              var roles = assigned(owner, body);
              if (db.find("admin-login", "platform", username).isPresent())
                throw Fault.conflict("账号已存在");
              String staff = id();
              db.put(
                  "admin-login",
                  "platform",
                  username,
                  d("staff_id", staff, "password", Credentials.password(pass), "totp", secret));
              first[0] = true;
              return db.put(
                  "admin-staff",
                  "platform",
                  staff,
                  d(
                      "id",
                      staff,
                      "name",
                      name,
                      "username",
                      username,
                      "title",
                      body.s("title"),
                      "status",
                      "active",
                      "role_ids",
                      roles));
            });
    return first[0] ? result.with("initial_password", pass, "totp_secret", secret) : result;
  }

  Doc manageable(String actor, String staff) {
    if (staff.equals("ops") || staff.equals(actor)) throw denied();
    var row = db.one("admin-staff", "platform", staff);
    var allowed = grants(actor);
    for (String role : strings(row, "role_ids"))
      if (!allowed.containsAll(strings(db.one("admin-role", "platform", role), "permissions")))
        throw denied();
    return row;
  }

  @PutMapping("/system/staff/{id}")
  Doc edit(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "admin-edit/" + id,
        key,
        body,
        () -> {
          var member = manageable(owner, id);
          if (body.s("title").length() > 20) throw Fault.bad("title");
          var roles = assigned(owner, body);
          String name = Shipping.text(body, "name", 20);
          sessions.revokeOthers("admin", id, "");
          return db.put(
              "admin-staff",
              "platform",
              id,
              member.with("name", name, "title", body.s("title"), "role_ids", roles));
        });
  }

  @PostMapping("/system/staff/{id}/{action:enable|disable}")
  Doc status(
      @RequestAttribute String owner,
      @PathVariable String id,
      @PathVariable String action,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "admin-" + action + "/" + id,
        key,
        d(),
        () -> {
          var staff = manageable(owner, id);
          sessions.revokeOthers("admin", id, "");
          return db.put(
              "admin-staff",
              "platform",
              id,
              staff.with("status", action.equals("enable") ? "active" : "disabled"));
        });
  }
}
