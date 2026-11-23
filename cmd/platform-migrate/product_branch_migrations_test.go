package main

import (
	"context"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"os"
	"path/filepath"
	"testing"
)

func TestProductBranchesUpgradeInEitherOrder(t *testing.T) {
	const visit = "0018_shop_product_visit.up.sql"
	const dead = "0019_dead_letter_handling.up.sql"
	const previous = "0018_dead_letter_handling.up.sql"
	const category = "0020_category_operations.up.sql"
	for _, first := range []string{visit, previous, category} {
		t.Run(first, func(t *testing.T) {
			ctx := t.Context()
			db := testkit.MySQL(t)
			conn, err := db.Conn(ctx)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := conn.ExecContext(context.Background(), "DROP DATABASE IF EXISTS product_db"); err != nil {
					t.Error(err)
				}
				if err := conn.Close(); err != nil {
					t.Error(err)
				}
			})
			dir := t.TempDir()
			write := func(name string, data []byte) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			read := func(name string) []byte {
				t.Helper()
				b, err := os.ReadFile(filepath.Join("../../services/product/migrations", name))
				if err != nil {
					t.Fatal(err)
				}
				return b
			}
			write("0001_fixture.up.sql", []byte("CREATE TABLE mq_dead_letter (consumer_group VARCHAR(80),topic VARCHAR(80))"))
			if first != visit {
				write(previous, read(dead))
				if first == category {
					write(category, read(category))
				}
			} else {
				write(visit, read(visit))
			}
			if err := migrate(ctx, conn, "product_db", dir); err != nil {
				t.Fatal(err)
			}
			if first != visit {
				if err := os.Remove(filepath.Join(dir, previous)); err != nil {
					t.Fatal(err)
				}
			}
			write(visit, read(visit))
			write(dead, read(dead))
			write(category, read(category))
			for range 2 {
				if err := migrate(ctx, conn, "product_db", dir); err != nil {
					t.Fatal(err)
				}
			}
			var n int
			if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM _vc_schema_migrations WHERE applied_at IS NOT NULL AND version IN (?,?,?)", visit, dead, category).Scan(&n); err != nil || n != 3 {
				t.Fatalf("迁移账本 %d, %v", n, err)
			}
		})
	}
}
