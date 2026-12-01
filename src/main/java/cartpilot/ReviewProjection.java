package cartpilot;

import static cartpilot.Doc.*;

import java.nio.charset.StandardCharsets;
import java.security.*;
import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
@RequestMapping("/api/admin/v1/ops/mq/order-review")
class ReviewProjection {
  static final String TOPIC = "review.submitted";
  final Store db;
  final OrderProjection deliveries;

  ReviewProjection(Store db, OrderProjection deliveries) {
    this.db = db;
    this.deliveries = deliveries;
  }

  static String signature(Doc claim) {
    var identity =
        List.of(
            claim.s("review_id"),
            claim.s("buyer"),
            claim.s("order_no"),
            claim.s("order_item_id"),
            claim.s("product_id"));
    try {
      return HexFormat.of()
          .formatHex(
              MessageDigest.getInstance("SHA-512")
                  .digest(json(identity).getBytes(StandardCharsets.UTF_8)));
    } catch (NoSuchAlgorithmException unavailable) {
      throw new IllegalStateException(unavailable);
    }
  }

  static void submit(Store db, String buyer, String no, Doc line, String reviewId) {
    String delivery = OrderProjection.enqueue(db.sql, buyer, no);
    var claim =
        d(
            "review_id",
            reviewId,
            "buyer",
            buyer,
            "order_no",
            no,
            "order_item_id",
            line.s("id"),
            "product_id",
            line.s("product_id"),
            "delivery_id",
            delivery);
    db.put("review-claim", buyer, line.s("id"), claim);
    db.put(
        "review-delivery",
        "platform",
        delivery,
        d("review_id", reviewId, "order_item_id", line.s("id"), "witness", signature(claim)));
  }

  static Doc apply(Store db, String buyer, Doc order, Doc delivery) {
    var claim = db.one("review-claim", buyer, delivery.s("order_item_id"));
    var review = db.one("review", "platform", delivery.s("review_id"));
    var lines = order.rows("lines");
    var line =
        lines.stream()
            .filter(l -> l.s("id").equals(claim.s("order_item_id")))
            .findFirst()
            .orElseThrow(Fault::missing);
    if (!order.s("order_no").equals(claim.s("order_no"))
        || !claim.s("review_id").equals(review.s("id"))
        || !line.s("product_id").equals(review.s("product_id"))
        || !delivery.s("witness").equals(signature(claim))) throw Fault.conflict("评价投递与原订单行不一致");
    if (Boolean.TRUE.equals(line.get("reviewed"))) return order;
    line.put("reviewed", true);
    return db.put("order", buyer, order.s("order_no"), order.with("lines", lines));
  }

  @GetMapping("/{event}/failures")
  Doc failures(@PathVariable String event) {
    var rows =
        db.list("dead-letter", "platform").stream()
            .filter(
                l ->
                    TOPIC.equals(l.s("topic"))
                        && event.equals(l.s("review_id"))
                        && l.s("status").equals("open"))
            .map(
                l ->
                    d(
                        "message_id",
                        l.s("delivery_id"),
                        "content_fingerprint",
                        l.s("witness"),
                        "failed_at",
                        l.s("first_failed_at")))
            .toList();
    return items(rows).with("event_id", event);
  }

  @PostMapping("/{event}/failures/{delivery}/replay")
  Doc replay(
      @RequestAttribute String owner,
      @PathVariable String event,
      @PathVariable String delivery,
      @RequestBody Doc b,
      @RequestHeader("Idempotency-Key") String key) {
    String reason = Shipping.text(b, "reason", 500);
    return db.once(
        owner,
        "review-replay/" + event + "/" + delivery,
        key,
        b,
        () -> {
          var metadata = db.one("review-delivery", "platform", delivery);
          if (!metadata.s("review_id").equals(event)) throw Fault.missing();
          var letter =
              db.list("dead-letter", "platform").stream()
                  .filter(
                      l ->
                          l.s("topic").equals(TOPIC)
                              && l.s("delivery_id").equals(delivery)
                              && l.s("status").equals("open"))
                  .findFirst()
                  .orElseThrow(() -> Fault.conflict("当前没有可重放的失败投递"));
          if (!letter.s("witness").equals(metadata.s("witness"))) throw Fault.conflict("事件摘要已变更");
          deliveries.resolve(owner, letter.s("id"), "replay", reason);
          return d(
              "event_id",
              event,
              "message_id",
              delivery,
              "status",
              "submitted",
              "content_fingerprint",
              metadata.s("witness"));
        });
  }
}
