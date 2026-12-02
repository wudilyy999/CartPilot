package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import java.util.*;
import org.junit.jupiter.api.Test;

class CouponSelectionTest {
  static Doc platform(String id, String kind, int threshold, int rate, int cap, int value) {
    return d(
        "id",
        id,
        "status",
        "unused",
        "expires_at",
        "2099-01-01T00:00:00Z",
        "template",
        d(
            "issuer",
            "platform",
            "kind",
            kind,
            "threshold_cents",
            threshold,
            "rate_permille",
            rate,
            "max_discount_cents",
            cap,
            "value",
            value));
  }

  @Test
  void automaticSelectionMatchesExhaustiveBasketsAndFallbackIsFeasible() {
    var random = new Random(1202);
    for (int sample = 0; sample < 100; sample++) {
      int shops = random.nextInt(1, 6), gross = 100 * shops;
      var groups = new ArrayList<Doc>();
      var sums = List.of(0);
      for (int shop = 0; shop < shops; shop++) {
        var options = new ArrayList<Doc>();
        var extended = new ArrayList<>(sums);
        for (int n = 0; n < 3; n++) {
          int saving = random.nextInt(1, 100);
          options.add(d("id", shop + "-" + n, "discount_cents", saving));
          for (int current : sums) extended.add(current + saving);
        }
        sums = extended;
        groups.add(d("shop", d("id", String.valueOf(shop)), "coupons", options));
      }
      var wallet =
          List.of(
              platform(
                  "flat",
                  "full_reduction",
                  random.nextInt(1, gross + 1),
                  0,
                  0,
                  random.nextInt(1, 100)),
              platform(
                  "rate",
                  "discount",
                  random.nextInt(1, gross + 1),
                  random.nextInt(1, 1000),
                  random.nextInt(1, 100),
                  0));
      int optimum = 0;
      for (int sum : sums)
        for (var coupon : wallet)
          optimum =
              Math.max(optimum, sum + Marketing.platformReduction(coupon, gross - sum, shops));
      for (int limit : List.of(0, 20000)) {
        var plan = CouponSelection.choose(groups, gross, wallet, limit);
        int sum = 0;
        for (var group : groups) {
          String choice = plan.obj("shop_coupons").s(group.obj("shop").s("id"));
          if (!choice.isBlank())
            sum +=
                group.rows("coupons").stream()
                    .filter(c -> c.s("id").equals(choice))
                    .findFirst()
                    .orElseThrow()
                    .n("discount_cents");
        }
        int platform = 0;
        for (var coupon : wallet)
          if (plan.s("platform_coupon_id").equals(coupon.s("id")))
            platform = Marketing.platformReduction(coupon, gross - sum, shops);
        assertEquals(limit > 0, plan.get("search_complete"));
        if (limit > 0) assertEquals(optimum, sum + platform, "basket " + sample);
        else assertTrue(sum + platform <= optimum && sum + platform >= Collections.max(sums));
      }
    }
  }
}
