package cartpilot;

import static cartpilot.Doc.*;

import java.math.BigDecimal;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/categories")
class CategoryAdmin {
  final Store db;
  final Catalog catalog;

  CategoryAdmin(Store db, Catalog catalog) {
    this.db = db;
    this.catalog = catalog;
  }

  static Map<String, Doc> index(Catalog catalog) {
    var result = new LinkedHashMap<String, Doc>();
    catalog.cats.forEach(
        (id, seed) ->
            result.put(
                id,
                seed.with(
                    "level", 1, "root_id", id, "commission_rate_bp", 0, "attributes", List.of())));
    for (var row : catalog.db.list("category", "catalog")) result.put(row.s("id"), row);
    for (var row : result.values())
      if (row.n("level") > 1)
        row.put("commission_rate_bp", result.get(row.s("root_id")).get("commission_rate_bp"));
    return result;
  }

  static List<Doc> tree(Catalog catalog) {
    var categories = index(catalog);
    var counts = new HashMap<String, Long>();
    for (var p : catalog.assortment(true)) {
      var node = categories.get(p.s("category_id"));
      while (node != null) {
        counts.merge(node.s("id"), 1L, Long::sum);
        node = categories.get(node.s("parent_id"));
      }
    }
    var nested = new LinkedHashMap<String, Doc>();
    var children = new HashMap<String, List<Doc>>();
    categories.forEach(
        (id, value) -> {
          List<Doc> list = new ArrayList<>();
          children.put(id, list);
          nested.put(
              id, value.with("children", list, "product_count", counts.getOrDefault(id, 0L)));
        });
    var roots = new ArrayList<Doc>();
    for (var node : nested.values()) {
      if (node.n("level") == 1) roots.add(node);
      else children.get(node.s("parent_id")).add(node);
    }
    return roots;
  }

  @GetMapping
  Doc categories() {
    var history = new LinkedHashMap<String, List<Doc>>();
    for (var change :
        db.list("category-commission", "platform").stream()
            .sorted(Comparator.comparing((Doc d) -> d.s("effective_at")).reversed())
            .toList())
      history.computeIfAbsent(change.s("category_id"), k -> new ArrayList<>()).add(change);
    return items(tree(catalog)).with("commission_history", history);
  }

  Doc node(String id) {
    return Optional.ofNullable(index(catalog).get(id)).orElseThrow(Fault::missing);
  }

  void unique(String parent, String name, String skip) {
    if (index(catalog).values().stream()
        .anyMatch(
            n ->
                n.s("parent_id").equals(parent)
                    && n.s("name").equals(name)
                    && !n.s("id").equals(skip))) throw Fault.conflict("同级类目名称重复");
  }

  @PostMapping
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "category-create",
        key,
        b,
        () -> {
          var parent = node(b.need("parent_id"));
          if (parent.n("level") >= 3) throw Fault.bad("parent_id");
          String name = Shipping.text(b, "name", 20), id = id();
          unique(parent.s("id"), name, "");
          return db.put(
              "category",
              "catalog",
              id,
              d(
                  "id",
                  id,
                  "name",
                  name,
                  "level",
                  parent.n("level") + 1,
                  "parent_id",
                  parent.s("id"),
                  "root_id",
                  parent.s("root_id"),
                  "commission_rate_bp",
                  parent.n("commission_rate_bp"),
                  "attributes",
                  List.of()));
        });
  }

  @PutMapping("/{id}")
  Doc rename(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "category-edit/" + id,
        key,
        b,
        () -> {
          var n = node(id);
          if (n.n("level") == 1) throw Fault.conflict("一级类目名称固定");
          String name = Shipping.text(b, "name", 20);
          unique(n.s("parent_id"), name, id);
          return db.put("category", "catalog", id, n.with("name", name));
        });
  }

  @PutMapping("/{id}/commission")
  Doc commission(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "category-rate/" + id,
        key,
        b,
        () -> {
          var n = node(id);
          if (n.n("level") != 1) throw Fault.bad("一级类目");
          int rate = Shipping.bounded(b, "rate_bp", 0, 3000);
          String reason = Shipping.text(b, "reason", 300);
          db.put(
              "category-commission",
              "platform",
              id(),
              d(
                  "category_id",
                  id,
                  "rate_bp",
                  rate,
                  "effective_at",
                  now(),
                  "actor",
                  owner,
                  "reason",
                  reason));
          return db.put("category", "catalog", id, n.with("commission_rate_bp", rate));
        });
  }

  @PutMapping("/{id}/attributes")
  Doc template(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "category-fields/" + id,
        key,
        b,
        () -> {
          var n = node(id);
          if (n.n("level") != 3) throw Fault.bad("三级类目");
          var rules = b.rows("items");
          if (rules.size() > 32) throw Fault.bad("属性数");
          var names = new HashSet<String>();
          var result = new ArrayList<Doc>();
          for (var rule : rules) {
            String name = Shipping.text(rule, "name", 40), type = rule.need("input_type");
            if (!names.add(name)
                || !Set.of("text", "number", "select", "multi_select").contains(type))
              throw Fault.bad("属性定义");
            var options = new ArrayList<String>();
            if (type.contains("select")) {
              if (!(rule.get("options") instanceof List<?> values)
                  || values.isEmpty()
                  || values.size() > 64) throw Fault.bad("options");
              for (var value : values) {
                if (!(value instanceof String v)
                    || v.isBlank()
                    || v.length() > 80
                    || v.contains(",")
                    || options.contains(v)) throw Fault.bad("options");
                options.add(v);
              }
            }
            result.add(
                d(
                    "name",
                    name,
                    "input_type",
                    type,
                    "options",
                    options,
                    "required",
                    Boolean.TRUE.equals(rule.get("required"))));
          }
          return db.put("category", "catalog", id, n.with("attributes", result));
        });
  }

  static void validate(Doc category, Doc attributes) {
    for (var field : category.rows("attributes")) {
      String name = field.s("name"), value = attributes.s(name);
      if (value.isBlank()) {
        if (Boolean.TRUE.equals(field.get("required"))) throw Fault.bad("attributes." + name);
        continue;
      }
      if (value.length() > 500) throw Fault.bad("attributes." + name);
      switch (field.s("input_type")) {
        case "select" -> {
          if (!((List<?>) field.get("options")).contains(value)) throw Fault.bad(name);
        }
        case "multi_select" -> {
          var choices = Arrays.asList(value.split(",", -1));
          if (!((List<?>) field.get("options")).containsAll(choices)
              || new HashSet<>(choices).size() != choices.size()) throw Fault.bad(name);
        }
        case "number" -> {
          try {
            new BigDecimal(value);
          } catch (NumberFormatException invalid) {
            throw Fault.bad(name);
          }
        }
      }
    }
  }

  static int fee(long paid, int rate) {
    return Math.toIntExact((paid * rate + 5000) / 10000);
  }
}
