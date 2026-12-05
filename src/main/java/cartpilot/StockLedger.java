package cartpilot;

import static cartpilot.Doc.*;

/** 库存变更与订单事务共同提交。业务号和类型组成唯一流水，重复操作由上层回执拦截。 */
final class StockLedger {
  static void append(
      Store db, String sku, String business, String type, int available, int reserved, int sold) {
    String key = type + "/" + business;
    if (db.find("stock-ledger", sku, key).isPresent()) throw Fault.conflict("库存流水已存在");
    db.put(
        "stock-ledger",
        sku,
        key,
        d(
            "id",
            key,
            "time",
            now(),
            "biz_no",
            business,
            "biz_type",
            type,
            "delta_available",
            available,
            "delta_reserved",
            reserved,
            "delta_sold",
            sold,
            "operator",
            "system"));
  }
}
