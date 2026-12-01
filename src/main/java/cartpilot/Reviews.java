package cartpilot;

import static cartpilot.Doc.*;

import java.time.*;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class Reviews {
  final Store db;
  final Catalog catalog;
  final Trade trade;

  Reviews(Store db, Catalog catalog, Trade trade) {
    this.db = db;
    this.catalog = catalog;
    this.trade = trade;
  }

  @GetMapping("/api/buyer/v1/reviews/eligibility")
  Doc eligibility(@RequestAttribute String owner, @RequestParam("order_item_id") String item) {
    for (var o : db.list("order", owner))
      for (var line : o.rows("lines"))
        if (item.equals(line.s("id"))) {
          String completed = o.s("completed_at");
          Instant deadline =
              completed.isBlank() ? null : Instant.parse(completed).plus(Duration.ofDays(15));
          boolean reviewed = Boolean.TRUE.equals(line.get("reviewed"));
          return d(
              "line",
              line,
              "order_no",
              o.s("order_no"),
              "shop",
              o.obj("shop"),
              "deadline",
              deadline == null ? null : deadline.toString(),
              "reviewed",
              reviewed,
              "allowed",
              o.s("status").equals("completed")
                  && !reviewed
                  && deadline != null
                  && Instant.now().isBefore(deadline),
              "submission_available",
              true);
        }
    throw Fault.missing();
  }

  @PostMapping("/api/buyer/v1/reviews")
  Doc create(
      @RequestAttribute String owner,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "review",
        key,
        b,
        () -> {
          String content = b.need("content");
          int rating = b.n("rating");
          if (content.length() < 5 || content.length() > 500 || rating < 1 || rating > 5)
            throw Fault.bad("评价");
          String item = b.need("order_item_id");
          var eligible = eligibility(owner, item);
          if (!Boolean.TRUE.equals(eligible.get("allowed"))) throw Fault.conflict("订单行不可评价");
          var line = eligible.obj("line");
          var o = db.one("order", owner, eligible.s("order_no"));
          var lines = o.rows("lines");
          for (var l : lines) if (l.s("id").equals(item)) l.put("reviewed", true);
          db.put("order", owner, o.s("order_no"), o.with("lines", lines));
          String id = id();
          String author =
              Boolean.TRUE.equals(b.get("anonymous"))
                  ? "匿名用户"
                  : db.one("profile", owner, owner).s("nickname");
          db.put(
              "review",
              "platform",
              id,
              d(
                  "id",
                  id,
                  "product_id",
                  line.s("product_id"),
                  "product_title",
                  line.s("title"),
                  "shop_id",
                  o.obj("shop").s("id"),
                  "image",
                  line.s("image"),
                  "rating",
                  rating,
                  "content",
                  content,
                  "spec",
                  line.s("spec_label"),
                  "author",
                  author,
                  "created_at",
                  now(),
                  "images",
                  List.of(),
                  "status",
                  "pending"));
          return d("id", id, "status", "pending");
        });
  }

  List<Doc> all() {
    return db.list("review", "platform");
  }

  static String band(Doc r) {
    int n = r.n("rating");
    return n >= 4 ? "good" : n == 3 ? "neutral" : "bad";
  }

  @GetMapping("/api/buyer/v1/products/{id}/reviews")
  Doc published(
      @PathVariable String id,
      @RequestParam(defaultValue = "all") String filter,
      @RequestParam(defaultValue = "0") int cursor) {
    catalog.product(id);
    var publicRows =
        all().stream()
            .filter(r -> id.equals(r.s("product_id")) && r.s("status").equals("published"))
            .sorted(Comparator.comparing((Doc r) -> r.s("created_at")).reversed())
            .toList();
    var counts = d("1", 0, "2", 0, "3", 0, "4", 0, "5", 0);
    for (var r : publicRows) counts.put(r.s("rating"), counts.n(r.s("rating")) + 1);
    var rows =
        publicRows.stream()
            .filter(
                r ->
                    switch (filter) {
                      case "positive" -> r.n("rating") >= 4;
                      case "negative" -> r.n("rating") <= 2;
                      case "with_images" -> !((List<?>) r.get("images")).isEmpty();
                      default -> true;
                    })
            .toList();
    int off = Math.max(0, cursor);
    return d(
        "items",
        rows.stream()
            .skip(off)
            .limit(10)
            .map(
                r -> {
                  var visible = r.with();
                  visible.remove("appeal_reason");
                  visible.remove("decision_reason");
                  return visible;
                })
            .toList(),
        "has_more",
        (long) off + 10 < rows.size(),
        "next_cursor",
        String.valueOf((long) off + 10),
        "summary",
        d(
            "count",
            publicRows.size(),
            "average",
            publicRows.stream().mapToInt(r -> r.n("rating")).average().orElse(0),
            "star_counts",
            counts,
            "tags",
            List.of()));
  }

  @GetMapping("/api/merchant/v1/reviews")
  Doc shopList(
      @RequestAttribute String owner,
      @RequestParam(defaultValue = "") String rating,
      @RequestParam(defaultValue = "") String replied,
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    var mine =
        all().stream()
            .filter(
                r ->
                    owner.equals(r.s("shop_id"))
                        && Set.of("published", "hidden").contains(r.s("status")))
            .toList();
    var counts = d("all", mine.size(), "good", 0, "neutral", 0, "bad", 0, "unreplied", 0);
    for (var r : mine) {
      counts.put(band(r), counts.n(band(r)) + 1);
      if (!r.containsKey("reply") && r.s("status").equals("published"))
        counts.put("unreplied", counts.n("unreplied") + 1);
    }
    return Backoffice.page(
            mine.stream()
                .filter(
                    r ->
                        (rating.isBlank() || band(r).equals(rating))
                            && (replied.isBlank() || r.containsKey("reply") == replied.equals("1")))
                .toList(),
            page,
            size)
        .with("counts", counts);
  }

  private Doc own(String shop, String id) {
    var r = db.one("review", "platform", id);
    if (!r.s("shop_id").equals(shop) || !r.s("status").equals("published")) throw Fault.missing();
    return r;
  }

  @PostMapping("/api/merchant/v1/reviews/{id}/reply")
  Doc reply(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "review-reply/" + id,
        key,
        b,
        () -> {
          var r = own(owner, id);
          String text = b.need("content");
          if (text.length() > 300) throw Fault.bad("content");
          if (r.containsKey("reply")) throw Fault.conflict("评价已有回复");
          return db.put("review", "platform", id, r.with("reply", text));
        });
  }

  @PostMapping("/api/merchant/v1/reviews/{id}/appeal")
  Doc appeal(
      @RequestAttribute String owner,
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "review-appeal/" + id,
        key,
        b,
        () -> {
          var r = own(owner, id);
          String reason = b.need("reason");
          if (reason.length() > 300) throw Fault.bad("reason");
          if (r.containsKey("appeal_status")) throw Fault.conflict("已有申诉记录");
          return db.put(
              "review",
              "platform",
              id,
              r.with("appeal_status", "pending", "appeal_reason", reason));
        });
  }

  Doc queue(boolean appeals, String after, int limit) {
    if (limit < 1 || limit > 100) throw Fault.bad("limit");
    var rows =
        all().stream()
            .filter(
                r ->
                    r.s(appeals ? "appeal_status" : "status").equals("pending")
                        && r.s("id").compareTo(after) > 0)
            .limit(limit + 1)
            .toList();
    var result =
        items(rows.stream().limit(limit).map(r -> r.with("reason", r.s("appeal_reason"))).toList());
    if (rows.size() > limit) result.put("next_id", rows.get(limit - 1).s("id"));
    return result;
  }

  @GetMapping("/api/admin/v1/reviews/pending")
  Doc pending(
      @RequestParam(defaultValue = "", name = "after_id") String after,
      @RequestParam(defaultValue = "20") int limit) {
    return queue(false, after, limit);
  }

  @GetMapping("/api/admin/v1/reviews/appeals")
  Doc appeals(
      @RequestParam(defaultValue = "", name = "after_id") String after,
      @RequestParam(defaultValue = "20") int limit) {
    return queue(true, after, limit);
  }

  @PostMapping({
    "/api/admin/v1/reviews/{id}/decision",
    "/api/admin/v1/reviews/appeals/{id}/decision"
  })
  Doc decision(
      @PathVariable String id,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key,
      jakarta.servlet.http.HttpServletRequest req) {
    boolean appeal = req.getRequestURI().contains("/appeals/");
    return moderate(id, b, key, appeal);
  }

  Doc moderate(String id, Doc input, String key, boolean appeal) {
    return db.once(
        "ops",
        (appeal ? "appeal-decision/" : "review-decision/") + id,
        key,
        input,
        () -> {
          var row = db.one("review", "platform", id);
          boolean approve =
              switch (input.need("decision")) {
                case "approve" -> true;
                case "reject" -> false;
                default -> throw Fault.bad("decision");
              };
          if (!row.s(appeal ? "appeal_status" : "status").equals("pending"))
            throw Fault.conflict("评价已处理");
          var next =
              appeal
                  ? row.with(
                      "appeal_status",
                      approve ? "accepted" : "rejected",
                      "status",
                      approve ? "hidden" : "published")
                  : row.with("status", approve ? "published" : "rejected");
          return db.put("review", "platform", id, next.with("decision_reason", input.s("reason")));
        });
  }
}
