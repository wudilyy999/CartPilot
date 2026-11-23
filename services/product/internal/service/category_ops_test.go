package service

import (
	"encoding/json"
	"github.com/Zesadv7/voyacart-agent/api/gen/product"
	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
	"github.com/Zesadv7/voyacart-agent/pkg/opsapi"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"github.com/google/uuid"
	"os"
	"strconv"
	"testing"
)

func TestOpsCategoryChangesReachCatalog(t *testing.T) {
	db := testkit.MySQL(t, "../../migrations")
	seed(t, t.Context(), db)
	if _, err := db.Exec("UPDATE category SET parent_id=1 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	ids, err := idgen.New(1)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, nil, "", ids)
	call := func(op string, q opsapi.CategoryChange) any {
		t.Helper()
		raw, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		out, err := s.CategoryOps(t.Context(), op, 9, raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	q := opsapi.CategoryChange{ID: 2, Name: "入耳式", RequestID: uuid.NewString()}
	out := call("category-create", q).(map[string]string)
	id, err := strconv.ParseInt(out["id"], 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if call("category-create", q).(map[string]string)["id"] != out["id"] {
		t.Fatal("重复新建")
	}
	call("category-rename", opsapi.CategoryChange{ID: 2, Name: "音频", RequestID: uuid.NewString()})
	off := false
	call("category-attributes", opsapi.CategoryChange{ID: id, RequestID: uuid.NewString(), Attributes: []opsapi.CategoryAttribute{{Name: "材质", InputType: "text", Filterable: &off}}})
	if _, err := db.Exec("UPDATE spu SET category_id=? WHERE id=100", id); err != nil {
		t.Fatal(err)
	}
	rate := 750
	call("category-commission", opsapi.CategoryChange{ID: 1, RequestID: uuid.NewString(), Rate: &rate})
	snaps, err := s.GetSkus(t.Context(), &product.GetSkusReq{SkuIds: []int64{1000}})
	if err != nil || len(snaps.Items) != 1 || snaps.Items[0].GetCommissionRateBp() != 750 {
		t.Fatal(snaps, err)
	}
	var path string
	if err := db.QueryRow("SELECT path FROM category WHERE id=?", id).Scan(&path); err != nil || path != "数码/音频/入耳式" {
		t.Fatal(path, err)
	}
	docs, err := s.ListSearchDocuments(t.Context(), &product.SearchDocumentsReq{})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range docs.Items {
		if d.Id == 100 {
			for _, a := range d.Attributes {
				if a.Name == "材质" {
					t.Fatal("关闭筛选的属性仍在索引")
				}
			}
		}
	}
	tree := call("category-list", opsapi.CategoryChange{}).(map[string]any)
	if len(tree["commission_history"].(map[string][]map[string]any)["1"]) != 1 {
		t.Fatal(tree)
	}
	// 用当前部署文件验证 0020 可以单独撤回和重新启用，类目业务数据继续保留。
	for _, direction := range []string{"down", "up"} {
		ddl, err := os.ReadFile("../../migrations/0020_category_operations." + direction + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.db.ExecContext(t.Context(), string(ddl)); err != nil {
			t.Fatal(err)
		}
	}
	if len(call("category-list", opsapi.CategoryChange{}).(map[string]any)["commission_history"].(map[string][]map[string]any)["1"]) != 0 {
		t.Fatal("回滚后审计辅助表仍有旧记录")
	}

}
