package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestShopStatsMigrationNumberGaps(t *testing.T) {
	for _, tc := range []struct{ domain, version, earlier, seed string }{
		{"product", "0018_shop_product_visit", "0017", "SELECT 1"},
		{"aftersale", "0014_shop_refund_stats", "0012", "CREATE TABLE aftersale(shop_id BIGINT,status VARCHAR(16),updated_at DATETIME(3))"},
	} {
		t.Run(tc.domain, func(t *testing.T) {
			db := testkit.MySQL(t)
			conn, err := db.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			var schema string
			if err := conn.QueryRowContext(t.Context(), "SELECT DATABASE()").Scan(&schema); err != nil {
				t.Fatal(err)
			}
			source, err := os.ReadFile(filepath.Join("../../services", tc.domain, "migrations", tc.version+".up.sql"))
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			write := func(name string, sql []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name+".up.sql"), sql, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("0001_base", []byte(tc.seed))
			write(tc.version, source)
			for i := 0; i < 2; i++ {
				if err := migrate(t.Context(), conn, schema, dir); err != nil {
					t.Fatal(err)
				}
			}
			write(tc.earlier+"_late", []byte("SELECT 1"))
			if err := migrate(t.Context(), conn, schema, dir); err == nil || !strings.Contains(err.Error(), "插入历史") {
				t.Fatalf("应拒绝历史补插 %v", err)
			}
			down, err := os.ReadFile(filepath.Join("../../services", tc.domain, "migrations", tc.version+".down.sql"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = conn.ExecContext(t.Context(), string(down)); err != nil {
				t.Fatal(err)
			}
		})
	}
}
