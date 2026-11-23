package service

import (
	"database/sql"
	"os"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func migration(t *testing.T, db *sql.DB, file string) {
	t.Helper()
	b, err := os.ReadFile("../../migrations/" + file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(b)); err != nil {
		t.Fatalf("执行 %s: %v", file, err)
	}
}

// 0006 把流水业务号放宽到 80（商品编辑带出的调整用 "edit:" + 36 字符的 UUID 幂等键）。
// 回滚不能再缩回 32：已有长业务号时 ALTER 会失败、迁移停在脏状态。回滚后长业务号原样保留，并能再次升级。
func TestMerchantStockDownKeepsLongBizNo(t *testing.T) {
	db := testkit.MySQL(t)
	for _, f := range []string{"0001_init.up.sql", "0002_dead_letter.up.sql", "0003_dead_letter_key.up.sql", "0004_flash_stock.up.sql", "0005_outbox.up.sql", "0006_merchant_stock.up.sql"} {
		migration(t, db, f)
	}
	bizNo := "edit:0f8fad5b-d9cb-469f-a165-70867728950e"
	if _, err := db.Exec(`INSERT INTO stock_ledger (id, sku_id, biz_type, biz_no, delta_available, delta_reserved, delta_sold, created_at)
VALUES (1, 1, 'adjust', ?, 5, 0, 0, UTC_TIMESTAMP(3))`, bizNo); err != nil {
		t.Fatal(err)
	}
	migration(t, db, "0006_merchant_stock.down.sql")
	var got string
	if err := db.QueryRow(`SELECT biz_no FROM stock_ledger WHERE id=1`).Scan(&got); err != nil || got != bizNo {
		t.Fatalf("回滚后业务号 = %q, %v", got, err)
	}
	migration(t, db, "0006_merchant_stock.up.sql")
}
