package cartpilot;

import static cartpilot.Doc.*;

import java.util.*;

/** 初次试算和创建会话共用的选券规则。后续手动改券沿用买家的选择。 */
final class CouponSelection {
  private record Pick(Pick previous, String shop, String coupon, int count) {
    static final Pick NONE = new Pick(null, "", "", 0);

    Pick add(String shop, Doc option) {
      return new Pick(this, shop, option.s("id"), count + 1);
    }

    Doc choices() {
      var map = d();
      for (Pick p = this; p != NONE; p = p.previous) map.put(p.shop, p.coupon);
      return map;
    }
  }

  static Doc choose(List<Doc> groups, int gross, List<Doc> wallet, int limit) {
    var reachable = new TreeMap<Integer, Pick>();
    reachable.put(0, Pick.NONE);
    int work = 0, greedyTotal = 0;
    var greedy = Pick.NONE;
    boolean exact = true;
    for (var group : groups) {
      String shop = group.obj("shop").s("id");
      var options = new TreeMap<Integer, Doc>();
      for (var option : group.rows("coupons"))
        options.putIfAbsent(option.n("discount_cents"), option);
      if (options.isEmpty()) continue;
      greedyTotal += options.lastKey();
      greedy = greedy.add(shop, options.lastEntry().getValue());
      long expansions = (long) options.size() * reachable.size();
      if (expansions > limit - work) exact = false;
      if (!exact) continue;
      work += (int) expansions;
      var next = new TreeMap<>(reachable);
      for (var state : reachable.entrySet())
        for (var option : options.entrySet()) {
          int sum = state.getKey() + option.getKey();
          var prior = next.get(sum);
          if (prior == null || prior.count > state.getValue().count + 1)
            next.put(sum, state.getValue().add(shop, option.getValue()));
        }
      reachable = next;
    }
    reachable.putIfAbsent(greedyTotal, greedy);
    int saving = greedyTotal;
    Pick shops = reachable.get(greedyTotal);
    String platform = "";
    // 固定平台券的门槛内，店铺优惠每多一分，平台减免最多下降一分。
    // 因而只需查找最高的、仍满足门槛的店铺优惠合计。
    for (var coupon : wallet) {
      var template = coupon.obj("template");
      if (!template.s("issuer").equals("platform")) continue;
      var candidate = reachable.floorEntry(gross - template.n("threshold_cents"));
      if (candidate == null) continue;
      int subsidy = Marketing.platformReduction(coupon, gross - candidate.getKey(), groups.size());
      int total = candidate.getKey() + subsidy;
      if (subsidy > 0 && total > saving) {
        saving = total;
        shops = candidate.getValue();
        platform = coupon.s("id");
      }
    }
    return d(
        "shop_coupons", shops.choices(), "platform_coupon_id", platform, "search_complete", exact);
  }
}
