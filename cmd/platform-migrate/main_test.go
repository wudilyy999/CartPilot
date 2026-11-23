package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestMigrationReplayAndFingerprint(t *testing.T) {
	ctx := context.Background()
	db := testkit.MySQL(t)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first := filepath.Join(dir, "0001_test.up.sql")
	if err := os.WriteFile(first, []byte("CREATE TABLE sample (id INT PRIMARY KEY); INSERT INTO sample VALUES (42)"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrate(ctx, conn, schema, dir); err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sample WHERE id=42").Scan(&count); err != nil || count != 1 {
		t.Fatalf("迁移数据 count=%d, err=%v", count, err)
	}
	if err := os.WriteFile(first, []byte("SELECT 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, conn, schema, dir); err == nil || !strings.Contains(err.Error(), "内容指纹") {
		t.Fatalf("已应用文件被修改后应拒绝迁移，实际 %v", err)
	}
}

func TestMigrationStopsAfterPartialDDL(t *testing.T) {
	ctx := context.Background()
	db := testkit.MySQL(t)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	var schema string
	if err := conn.QueryRowContext(ctx, "SELECT DATABASE()").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	first := filepath.Join(dir, "0001_partial.up.sql")
	if err := os.WriteFile(first, []byte("CREATE TABLE sample (id INT PRIMARY KEY); SELECT * FROM missing_table"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := migrate(ctx, conn, schema, dir); err == nil {
		t.Fatal("首轮迁移本应遇到失败的第二条 SQL")
	}
	if err := migrate(ctx, conn, schema, dir); err == nil || !strings.Contains(err.Error(), "未完整提交") {
		t.Fatalf("应阻止重复执行可能部分成功的 DDL，实际 %v", err)
	}
}
