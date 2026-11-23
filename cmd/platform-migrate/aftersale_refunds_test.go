package main

import (
	"os"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestRepairRefundTradeUsesRealOrderItem(t *testing.T) {
	ctx := t.Context()
	db := testkit.MySQL(t, "../../services/aftersale/migrations")
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	run := func(q string) {
		if _, err := conn.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	run(`CREATE TABLE shop_order_07(order_no VARCHAR(32) PRIMARY KEY,shop_id BIGINT,buyer_id BIGINT,trade_no VARCHAR(32));
 CREATE TABLE order_item_07(id BIGINT PRIMARY KEY,buyer_id BIGINT,order_no VARCHAR(32));
 INSERT INTO shop_order_07 VALUES ('o',5,7,'trade');
 INSERT INTO order_item_07 VALUES (91,7,'o');
 INSERT INTO aftersale(as_no,order_no,order_item_id,buyer_id,shop_id,type,status,quantity,amount_cents,deadline_at,created_at,updated_at)
 VALUES ('a1','o',91,7,5,'refund_only','refunded',1,30,NOW(),NOW(),NOW()),
 ('a2','o',92,7,5,'refund_only','refunded',1,40,NOW(),NOW(),NOW());
 INSERT INTO trade_refund_total VALUES ('trade',10)`)
	if err := reconcileAftersaleRefunds(ctx, conn, schema); err == nil {
		t.Fatal("无法关联订单行须阻断")
	}
	var untouched int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM aftersale WHERE trade_no=''").Scan(&untouched); err != nil || untouched != 2 {
		t.Fatal(untouched, err)
	}
	run("INSERT INTO order_item_07 VALUES (92,7,'o')")
	run(`INSERT INTO aftersale(as_no,trade_no,order_no,order_item_id,buyer_id,shop_id,type,status,quantity,amount_cents,deadline_at,created_at,updated_at)
 VALUES ('pending','trade','o',93,7,5,'refund_only','refunding',1,20,NOW(),NOW(),NOW()),
 ('requested','trade','o',94,7,5,'refund_only','requested',1,50,NOW(),NOW(),NOW());
 INSERT INTO refund_saga(id,as_no,status,created_at,updated_at) VALUES (1,'pending','running',NOW(),NOW()),(2,'a1','done',NOW(),NOW())`)
	for range 2 {
		if err := reconcileAftersaleRefunds(ctx, conn, schema); err != nil {
			t.Fatal(err)
		}
	}
	var count, cents int
	if err := conn.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM aftersale WHERE trade_no='trade' AND status='refunded'),refunded_cents FROM trade_refund_total WHERE trade_no='trade'").Scan(&count, &cents); err != nil || count != 2 || cents != 80 {
		t.Fatal(count, cents, err)
	}
	for _, direction := range []string{"down", "up"} {
		migration, err := os.ReadFile("../../services/aftersale/migrations/0013_refund_shipping." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		run(string(migration))
	}
	var goods int
	if err := conn.QueryRowContext(ctx, "SELECT goods_cents FROM order_refund_goods WHERE order_no='o'").Scan(&goods); err != nil || goods != 90 {
		t.Fatalf("升级前已退款及已冻结商品金额 %d，期望 90: %v", goods, err)
	}
}
