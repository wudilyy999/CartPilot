package agent

import (
	"encoding/json"
	"github.com/Zesadv7/voyacart-agent/pkg/testkit"
	"strings"
	"testing"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/product"
)

func TestDraftModelFieldContract(t *testing.T) {
	in := ProductDraftInput{Title: "轻便纯棉衬衫", Template: []*product.CategoryAttribute{{Name: "面料", InputType: "select", Options: []string{"纯棉"}}}}
	valid := `{"suggestions":[{"field":"attribute:面料","suggested":"纯棉","quote":"纯棉衬衫"}]}`
	out, err := in.suggestions(valid)
	if err != nil || len(out) != 1 || out[0].Evidence != "商品原文：纯棉衬衫" || out[0].Current != "" {
		t.Fatal(out, err)
	}
	for _, bad := range []string{
		strings.Replace(valid, "attribute:面料", "price_cents", 1), strings.Replace(valid, "attribute:面料", "attribute:质保", 1),
		strings.Replace(valid, `"纯棉衬衫"`, `"不存在的资料"`, 1), strings.Replace(valid, `"纯棉"`, `"衬衫"`, 1),
		strings.Replace(valid, `"quote"`, `"price":5,"quote"`, 1), valid + valid, `{}`, `{"suggestions":null}`,
	} {
		if _, err := in.suggestions(bad); err == nil {
			t.Fatalf("错误接受 %s", bad)
		}
	}
	if out, err := in.suggestions(`{"suggestions":[]}`); err != nil || len(out) != 0 {
		t.Fatal(out, err)
	}
}
func TestDraftRequiresMerchantEmployeeScope(t *testing.T) {
	ok := Principal{ID: 1, ShopID: 10, Role: "merchant", Act: "user", Scopes: []string{"assistant.use", "product.write"}}
	if err := draftAccess(ok); err != nil {
		t.Fatal(err)
	}
	for _, p := range []Principal{{ID: 1, Role: "buyer", Act: "user", Scopes: ok.Scopes}, {ID: 1, ShopID: 10, Role: "merchant", Act: "agent", Scopes: ok.Scopes}, {ID: 1, ShopID: 10, Role: "merchant", Act: "user", Scopes: []string{"product.write"}}, {ID: 1, ShopID: 10, Role: "merchant", Act: "user", Scopes: []string{"assistant.use"}}} {
		if draftAccess(p) == nil {
			t.Fatal(p)
		}
	}
}

func TestDraftAbandonedWorkerExpires(t *testing.T) {
	r, prefix := testkit.Redis(t)
	s := &Service{Redis: r, Prefix: prefix}
	row := draftRecord{Task: draftTask{ID: "test", Status: "running"}, Fingerprint: "same", Until: time.Now().Add(-time.Second)}
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	key := prefix + "draft:merchant:1:10:test"
	if err := r.Set(t.Context(), key, b, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	task, err := s.readDraft(t.Context(), key, "same", "")
	if err != nil || task.Status != "failed" || task.Error == "" {
		t.Fatal(task, err)
	}
	won, err := closeDraft.Run(t.Context(), r, []string{key}, b, "late completion").Int()
	if err != nil || won != 0 {
		t.Fatal(won, err)
	}
}
