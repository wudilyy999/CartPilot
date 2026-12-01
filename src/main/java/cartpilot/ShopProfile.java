package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;
import org.springframework.web.bind.annotation.*;

@RestController
class ShopProfile {
  final Store db;
  final Catalog catalog;
  final Images images;

  ShopProfile(Store db, Catalog catalog, Images images) {
    this.db = db;
    this.catalog = catalog;
    this.images = images;
  }

  @GetMapping("/api/merchant/v1/shop/profile")
  Doc profile(@RequestAttribute String owner) {
    var shop = catalog.shop(owner);
    var view =
        d(
            "id",
            owner,
            "name",
            shop.s("name"),
            "wordmark",
            shop.s("wordmark"),
            "intro",
            shop.s("intro"),
            "logo",
            shop.get("logo"),
            "rating",
            shop.getOrDefault("rating", 0),
            "followers",
            shop.getOrDefault("followers", 0),
            "opened_at",
            shop.get("opened_at"));
    db.find("shop-rename", "platform", owner).ifPresent(r -> view.put("pending_name", r.s("name")));
    return view;
  }

  private void requireAvailable(String shop, String desired) {
    if (catalog.allShops().stream()
        .anyMatch(s -> !s.s("id").equals(shop) && s.s("name").equalsIgnoreCase(desired)))
      throw new Fault(422, "SHOP_NAME_TAKEN", "店铺名称已被使用");
  }

  @PutMapping("/api/merchant/v1/shop/profile")
  Doc save(
      @RequestAttribute String owner,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    String name = Shipping.text(body, "name", 30),
        intro = Shipping.text(body, "intro", 200),
        logo = body.s("logo");
    return db.once(
        owner,
        "shop-profile",
        key,
        body,
        () -> {
          var shop = catalog.shop(owner);
          if (!logo.isBlank()) images.requireProductImage(owner, logo);
          requireAvailable(owner, name);
          db.put("shop", "catalog", owner, shop.with("intro", intro, "logo", logo));
          if (name.equals(shop.s("name"))) db.del("shop-rename", "platform", owner);
          else
            db.put(
                "shop-rename",
                "platform",
                owner,
                d(
                    "shop_id",
                    owner,
                    "previous_name",
                    shop.s("name"),
                    "name",
                    name,
                    "revision",
                    id(),
                    "submitted_at",
                    now()));
          return profile(owner);
        });
  }

  @GetMapping("/api/admin/v1/shop-name-reviews")
  Doc queue(
      @RequestParam(defaultValue = "1") int page,
      @RequestParam(defaultValue = "20", name = "page_size") int size) {
    return Backoffice.page(db.list("shop-rename", "platform"), page, size);
  }

  @PostMapping("/api/admin/v1/shop-name-reviews/{shopId}/decision")
  Doc decide(
      @RequestAttribute String owner,
      @PathVariable String shopId,
      @RequestBody Doc body,
      @RequestHeader("Idempotency-Key") String key) {
    return db.once(
        owner,
        "shop-rename-review/" + shopId,
        key,
        body,
        () -> {
          var request = db.one("shop-rename", "platform", shopId);
          if (!request.s("revision").equals(body.need("revision")))
            throw new Fault(412, "VERSION_MISMATCH", "改名申请已更新");
          String decision = body.need("decision");
          if (decision.equals("approve")) {
            requireAvailable(shopId, request.s("name"));
            db.put("shop", "catalog", shopId, catalog.shop(shopId).with("name", request.s("name")));
          } else if (!decision.equals("reject") || body.s("reason").isBlank())
            throw Fault.bad("决定或原因");
          db.put(
              "shop-name-history",
              shopId,
              request.s("revision"),
              request.with(
                  "decision", decision, "reason", body.s("reason"), "actor", owner, "at", now()));
          db.del("shop-rename", "platform", shopId);
          return d("shop_id", shopId, "decision", decision);
        });
  }
}
