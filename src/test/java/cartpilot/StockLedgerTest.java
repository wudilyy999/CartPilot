package cartpilot;

import static cartpilot.Doc.*;
import static org.junit.jupiter.api.Assertions.*;

import java.nio.file.Path;
import java.time.*;
import java.util.*;
import org.junit.jupiter.api.*;
import org.junit.jupiter.api.io.TempDir;

class StockLedgerTest {
  @TempDir Path directory;
  MigrationFixture f;
  Catalog cat;
  Trade trade;
  Backoffice office;
  String a, b;

  @BeforeEach
  void open() throws Exception {
    f = new MigrationFixture(directory);
    cat = new Catalog(f.db);
    var marketing = new Marketing(f.db, cat, new Shipping(f.db, cat));
    trade = new Trade(f.db, cat, marketing);
    office = new Backoffice(f.db, cat, trade);
    String product = id();
    a = id();
    b = id();
    var variants = new ArrayList<Doc>();
    for (String sku : List.of(a, b)) {
      var variant =
          d(
              "id",
              sku,
              "product_id",
              product,
              "spec",
              d(),
              "price_cents",
              2500,
              "stock",
              10,
              "weight_g",
              100);
      variants.add(variant);
      f.db.put("sku", "catalog", sku, variant);
      f.db.sql.update("insert into inventory(sku,price,stock) values(?,?,10)", sku, 2500);
    }
    f.db.put(
        "product", "catalog", product, cat.product("P1001").with("id", product, "skus", variants));
    address(f.owner);
  }

  @AfterEach
  void close() {
    f.close();
  }

  void address(String owner) {
    f.db.put(
        "address",
        owner,
        "address",
        d(
            "id",
            "address",
            "receiver",
            "合成买家",
            "region",
            "上海",
            "detail",
            "测试",
            "phone_masked",
            "139****0000",
            "is_default",
            true));
  }

  Doc prepare() {
    return trade.checkout(
        f.owner,
        id(),
        d(
            "source",
            "buy_now",
            "items",
            List.of(d("sku_id", a, "quantity", 2), d("sku_id", b, "quantity", 3))));
  }

  Doc request(Doc checkout) {
    return d("checkout_session_id", checkout.s("id"), "version", checkout.s("version"));
  }

  int stock(String sku) {
    return f.db.sql.queryForObject("select stock from inventory where sku=?", Integer.class, sku);
  }

  List<Doc> ledger(String sku, String type) {
    return f.db.list("stock-ledger", sku).stream()
        .filter(r -> r.s("biz_type").equals(type))
        .toList();
  }

  @Test
  void multiLineReserveCancelAndPayAreAtomicAndIdempotent() {
    var input = request(prepare());
    String key = id();
    var first = trade.order(f.owner, key, input);
    assertEquals(first, trade.order(f.owner, key, input));
    assertEquals(8, stock(a));
    assertEquals(7, stock(b));
    assertEquals(1, ledger(a, "reserve").size());
    assertEquals(1, ledger(b, "reserve").size());
    String cancelKey = id(), no = first.rows("orders").getFirst().s("order_no");
    assertEquals(office.cancel(f.owner, no, cancelKey), office.cancel(f.owner, no, cancelKey));
    assertEquals(10, stock(a));
    assertEquals(10, stock(b));
    assertEquals(1, ledger(a, "release").size());
    assertEquals(1, ledger(b, "release").size());
    var second = trade.order(f.owner, id(), request(prepare()));
    String payKey = id();
    var body = d("channel", "mockpay_wallet");
    assertEquals(
        trade.pay(f.owner, second.s("trade_no"), body, payKey),
        trade.pay(f.owner, second.s("trade_no"), body, payKey));
    assertEquals(1, ledger(a, "paid").size());
    assertEquals(1, ledger(b, "paid").size());
    assertEquals(8, stock(a));
    assertEquals(7, stock(b));
    for (var entry : Map.of(a, 2, b, 3).entrySet()) {
      var rows = f.db.list("stock-ledger", entry.getKey());
      assertEquals(-entry.getValue(), rows.stream().mapToInt(r -> r.n("delta_available")).sum());
      assertEquals(0, rows.stream().mapToInt(r -> r.n("delta_reserved")).sum());
      assertEquals(entry.getValue(), rows.stream().mapToInt(r -> r.n("delta_sold")).sum());
    }
  }

  @Test
  void failureOnASecondLineRollsBackTheFirstStockLedgerAndReceipt() {
    var input = request(prepare());
    String key = id();
    f.db.sql.update("update inventory set stock=0 where sku=?", b);
    assertEquals(409, assertThrows(Fault.class, () -> trade.order(f.owner, key, input)).status);
    assertEquals(10, stock(a));
    assertTrue(f.db.list("stock-ledger", a).isEmpty());
    assertTrue(f.db.find("receipt", f.owner, key).isEmpty());
    f.db.sql.update("update inventory set stock=10 where sku=?", b);
    var result = trade.order(f.owner, key, input);
    assertEquals(result, trade.order(f.owner, key, input));
    assertEquals(1, ledger(a, "reserve").size());
    assertEquals(1, ledger(b, "reserve").size());
  }

  @Test
  void duplicateLedgerIsRejectedAndRollsBackItsSurroundingStockMutation() {
    String business = id();
    f.db.write(
        () -> {
          StockLedger.append(f.db, a, business, "reserve", -1, 1, 0);
          return true;
        });
    assertThrows(
        Fault.class,
        () ->
            f.db.write(
                () -> {
                  f.db.sql.update("update inventory set stock=stock-1 where sku=?", a);
                  StockLedger.append(f.db, a, business, "reserve", -1, 1, 0);
                  return true;
                }));
    assertEquals(10, stock(a));
    assertEquals(1, ledger(a, "reserve").size());
  }

  @Test
  void flashAllocationPaymentAndCancellationBeforeAndAfterEndConserveEveryUnit() {
    var flash = new FlashSales(f.db, trade, office, cat);
    var now = Instant.now();
    var session =
        flash.create(
            d(
                "title",
                "测试秒杀",
                "register_deadline",
                now.plusSeconds(60).toString(),
                "starts_at",
                now.plusSeconds(90).toString(),
                "ends_at",
                now.plusSeconds(180).toString()),
            id());
    var item =
        flash.register(
            "s-voyage",
            session.s("id"),
            d("sku_id", a, "quantity", 4, "per_user_limit", 1, "flash_price_cents", 1),
            id());
    var approve = d("decision", "approve");
    String approveKey = id();
    assertEquals(
        flash.decide(item.s("id"), approve, approveKey),
        flash.decide(item.s("id"), approve, approveKey));
    assertEquals(6, stock(a));
    f.db.put(
        "flash-session",
        "platform",
        session.s("id"),
        session.with("starts_at", now.minusSeconds(1).toString()));
    flash.warm(session.s("id"));
    var token = flash.admit(f.owner, item.s("id"), d("address_id", "address"), id());
    String key = id();
    var paid = flash.submit(f.owner, item.s("id"), token, key);
    assertEquals(paid, flash.submit(f.owner, item.s("id"), token, key));
    trade.pay(f.owner, paid.s("trade_no"), d("channel", "mockpay_wallet"), id());
    String other = "other-" + id();
    address(other);
    var before =
        flash.submit(
            other,
            item.s("id"),
            flash.admit(other, item.s("id"), d("address_id", "address"), id()),
            id());
    String no =
        f.db.one("trade", other, before.s("trade_no")).rows("orders").getFirst().s("order_no");
    office.cancel(other, no, id());
    assertEquals(3, f.db.one("flash-item", "platform", item.s("id")).n("remaining"));
    assertEquals(6, stock(a));
    var after =
        flash.submit(
            other,
            item.s("id"),
            flash.admit(other, item.s("id"), d("address_id", "address"), id()),
            id());
    f.db.put(
        "flash-session",
        "platform",
        session.s("id"),
        f.db
            .one("flash-session", "platform", session.s("id"))
            .with("ends_at", now.minusMillis(1).toString()));
    flash.releaseEnded();
    flash.releaseEnded();
    assertEquals(8, stock(a));
    no = f.db.one("trade", other, after.s("trade_no")).rows("orders").getFirst().s("order_no");
    String closeKey = id();
    assertEquals(office.cancel(other, no, closeKey), office.cancel(other, no, closeKey));
    assertEquals(9, stock(a));
    assertEquals(1, ledger(a, "flash_allocate").size());
    assertEquals(1, ledger(a, "flash_end").size());
    assertEquals(1, ledger(a, "flash_release").size());
    assertEquals(1, ledger(a, "paid").size());
    var rows = f.db.list("stock-ledger", a);
    assertEquals(-1, rows.stream().mapToInt(r -> r.n("delta_available")).sum());
    assertEquals(0, rows.stream().mapToInt(r -> r.n("delta_reserved")).sum());
    assertEquals(1, rows.stream().mapToInt(r -> r.n("delta_sold")).sum());
  }

  @Test
  void aNewIntentCanInvalidateAnUnresolvedQuoteByLockingItsCoupon() {
    var template =
        trade.marketing.template(
            "s-voyage",
            d(
                "title",
                "合成并发券",
                "kind",
                "full_reduction",
                "value",
                1,
                "threshold_cents",
                2,
                "total",
                1,
                "per_user_limit",
                1,
                "valid_from",
                Instant.now().minusSeconds(60).toString(),
                "valid_to",
                Instant.now().plusSeconds(600).toString()),
            id());
    trade.marketing.claim(f.owner, template.s("id"), id());
    var unknownIntent = request(prepare());
    var laterIntent = trade.order(f.owner, id(), request(prepare()));
    var failure = assertThrows(Fault.class, () -> trade.order(f.owner, id(), unknownIntent));
    assertEquals("所选券已失效", failure.getMessage());
    assertEquals(8, stock(a));
    assertEquals(7, stock(b));
    office.cancel(f.owner, laterIntent.rows("orders").getFirst().s("order_no"), id());
    var resumed = trade.order(f.owner, id(), unknownIntent);
    assertEquals("pending_payment", resumed.s("status"));
    assertEquals(8, stock(a));
    assertEquals(7, stock(b));
  }
}
