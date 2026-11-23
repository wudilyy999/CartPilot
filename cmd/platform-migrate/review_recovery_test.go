package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestReviewRecoveryFromEitherApplied0009(t *testing.T) {
	const productDir = "../../services/product/migrations"
	const migration = "0009_buyer_review.up.sql"
	const recovery = "0010_review_recovery.up.sql"
	for _, version := range []string{"7ad715b", "current"} {
		t.Run(version, func(t *testing.T) {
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
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := conn.ExecContext(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			copyMigration := func(src, dst string) {
				t.Helper()
				b, err := os.ReadFile(src)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, dst), b, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			files, err := filepath.Glob(filepath.Join(productDir, "*.up.sql"))
			if err != nil {
				t.Fatal(err)
			}
			for _, file := range files {
				if name := filepath.Base(file); name < migration {
					copyMigration(file, name)
				}
			}
			if err := migrate(ctx, conn, "product_db", dir); err != nil {
				t.Fatal(err)
			}
			exec(`INSERT INTO spu(id,shop_id,category_id,title,rating_avg,rating_count,created_at,updated_at)
VALUES (100,10,1,'测试商品',4.8,120,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)),
       (101,10,1,'只有目录评分',4.2,8,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3)),
       (102,10,1,'零目录基线',0,0,UTC_TIMESTAMP(3),UTC_TIMESTAMP(3))`)
			exec(`INSERT INTO review(id,spu_id,sku_id,buyer_id,rating,content,images,status,created_at)
VALUES (1,100,1000,41,5,'历史公开','[]','visible',UTC_TIMESTAMP(3)),
       (2,100,1000,41,1,'历史驳回','[]','rejected',UTC_TIMESTAMP(3)),
       (7,102,1020,41,2,'零基线历史评价','[]','visible',UTC_TIMESTAMP(3))`)
			source := filepath.Join(productDir, migration)
			old := source
			if version == "7ad715b" {
				old = "testdata/0009_buyer_review.7ad715b.sql"
			}
			copyMigration(old, migration)
			if err := migrate(ctx, conn, "product_db", dir); err != nil {
				t.Fatal(err)
			}
			var previous, status string
			if err := conn.QueryRowContext(ctx, "SELECT fingerprint FROM _vc_schema_migrations WHERE version=?", migration).Scan(&previous); err != nil {
				t.Fatal(err)
			}
			wantStatus := "visible"
			if version == "7ad715b" {
				wantStatus = "legacy_hidden"
			}
			if err := conn.QueryRowContext(ctx, "SELECT status FROM review WHERE id=1").Scan(&status); err != nil || status != wantStatus {
				t.Fatalf("恢复前应为 %s，实际 %s，%v", wantStatus, status, err)
			}
			exec(`INSERT INTO review(id,spu_id,sku_id,buyer_id,rating,content,images,status,created_at,
order_item_id,submission_key,reviewer_id,decision_request_id,decision_reason,reviewed_at)
VALUES (3,100,1000,42,3,'已审核','[]','visible',UTC_TIMESTAMP(3),301,'submit-3',99,'approve-3','',UTC_TIMESTAMP(3)),
       (4,100,1000,42,1,'待审核','[]','pending',UTC_TIMESTAMP(3),302,'submit-4',NULL,NULL,'',NULL),
       (5,100,1000,42,2,'新驳回','[]','rejected',UTC_TIMESTAMP(3),303,'submit-5',99,'reject-5','测试原因',UTC_TIMESTAMP(3)),
       (6,100,1000,42,1,'带提交键的隔离行','[]','legacy_hidden',UTC_TIMESTAMP(3),NULL,'submit-6',NULL,NULL,'',NULL),
       (8,102,1020,43,5,'零基线新通过','[]','visible',UTC_TIMESTAMP(3),304,'submit-8',99,'approve-8','',UTC_TIMESTAMP(3))`)
			copyMigration(filepath.Join(productDir, recovery), recovery)
			// 即使账本是已知旧指纹，也不能用第三种文件替代当前 0009。
			if err := os.WriteFile(filepath.Join(dir, migration), []byte("SELECT 1"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := migrate(ctx, conn, "product_db", dir); err == nil || !strings.Contains(err.Error(), "内容指纹") {
				t.Fatalf("非白名单文件应被拒绝，实际 %v", err)
			}
			copyMigration(source, migration)
			exec("UPDATE _vc_schema_migrations SET fingerprint=? WHERE version=?", strings.Repeat("f", 64), migration)
			if err := migrate(ctx, conn, "product_db", dir); err == nil || !strings.Contains(err.Error(), "内容指纹") {
				t.Fatalf("未知账本指纹应被拒绝，实际 %v", err)
			}
			exec("UPDATE _vc_schema_migrations SET fingerprint=? WHERE version=?", previous, migration)
			for range 2 {
				if err := migrate(ctx, conn, "product_db", dir); err != nil {
					t.Fatal(err)
				}
			}
			var stored string
			if err := conn.QueryRowContext(ctx, "SELECT fingerprint FROM _vc_schema_migrations WHERE version=?", migration).Scan(&stored); err != nil || stored != previous {
				t.Fatalf("账本应保留实际执行的指纹，实际 %s，%v", stored, err)
			}
			var count int
			if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM review WHERE
(id=1 AND status='visible' AND content='历史公开' AND order_item_id IS NULL AND reviewer_id IS NULL)
OR (id=2 AND status='rejected' AND content='历史驳回')
OR (id=3 AND status='visible' AND order_item_id=301 AND submission_key='submit-3' AND reviewer_id=99 AND decision_request_id='approve-3' AND reviewed_at IS NOT NULL)
OR (id=4 AND status='pending' AND order_item_id=302 AND submission_key='submit-4' AND reviewer_id IS NULL)
OR (id=5 AND status='rejected' AND order_item_id=303 AND submission_key='submit-5' AND reviewer_id=99 AND decision_request_id='reject-5' AND decision_reason='测试原因' AND reviewed_at IS NOT NULL)
OR (id=6 AND status='legacy_hidden' AND submission_key='submit-6')
OR (id=7 AND status='visible' AND order_item_id IS NULL)
OR (id=8 AND status='visible' AND order_item_id=304 AND reviewer_id=99)`).Scan(&count); err != nil || count != 8 {
				t.Fatalf("应仅恢复带旧标记的历史可见行，匹配 %d，%v", count, err)
			}
			if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM spu WHERE
(id=100 AND catalog_rating_avg=4.8 AND catalog_rating_count=120 AND rating_review_points=3 AND rating_avg=4.8 AND rating_count=121)
OR (id=101 AND rating_avg=4.2 AND rating_count=8)
OR (id=102 AND catalog_rating_count=0 AND rating_review_points=7 AND rating_avg=3.5 AND rating_count=2)`).Scan(&count); err != nil || count != 3 {
				t.Fatalf("目录基线、可归属评价或零基线汇总不符，匹配 %d，%v", count, err)
			}
		})
	}
}
