package store_test

import (
	"database/sql"
	"fmt"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/store"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
)

func TestPageSnapshotSurvivesNewRow(t *testing.T) {
	ctx := t.Context()
	db := testkit.MySQL(t)
	if _, err := db.ExecContext(ctx, "CREATE TABLE sample(id INT PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	err := store.ReadSnapshot(ctx, db, func(tx *sql.Tx) error {
		var before, after int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sample").Scan(&before); err != nil {
			return err
		}
		if _, err := db.ExecContext(ctx, "INSERT INTO sample VALUES (1)"); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sample").Scan(&after); err != nil {
			return err
		}
		if before != 0 || after != before {
			return fmt.Errorf("同一页前后数量变化 %d/%d", before, after)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var current int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sample").Scan(&current); err != nil || current != 1 {
		t.Fatalf("新快照应可见已提交数据 %d, %v", current, err)
	}
}
