package sharding

import (
	"database/sql"
	"testing"

	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
)

func router(t *testing.T) (*Router, *sql.DB, *sql.DB) {
	t.Helper()
	a, b := &sql.DB{}, &sql.DB{}
	r, err := New([]*sql.DB{a, b}, 32)
	if err != nil {
		t.Fatal(err)
	}
	return r, a, b
}

func TestRouteByBuyerAndNoAgree(t *testing.T) {
	r, a, b := router(t)
	g, _ := idgen.New(3)
	id, _ := g.Next()
	cases := []struct {
		buyer int64
		db    *sql.DB
		table string
	}{
		{0, a, "trade_00"}, {31, a, "trade_31"}, {32, b, "trade_32"}, {63, b, "trade_63"}, {64, a, "trade_00"}, {97, b, "trade_33"},
	}
	for _, c := range cases {
		byBuyer := r.ByBuyer(c.buyer)
		if byBuyer.DB != c.db || byBuyer.Table("trade") != c.table {
			t.Fatalf("buyer %d -> %s", c.buyer, byBuyer.Table("trade"))
		}
		byNo, err := r.ByNo(idgen.BizNo('T', id, idgen.Gene(c.buyer)))
		if err != nil {
			t.Fatal(err)
		}
		if byNo != byBuyer {
			t.Fatalf("buyer %d: by no %+v != by buyer %+v", c.buyer, byNo.Index, byBuyer.Index)
		}
	}
}

func TestSQLRewritesTables(t *testing.T) {
	r, _, _ := router(t)
	got := r.ByShard(37).SQL("SELECT * FROM {shop_order} o JOIN {order_item} i ON i.order_no=o.order_no", "shop_order", "order_item")
	want := "SELECT * FROM shop_order_37 o JOIN order_item_37 i ON i.order_no=o.order_no"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestNewRejectsWrongShape(t *testing.T) {
	if _, err := New([]*sql.DB{{}, {}}, 16); err == nil {
		t.Fatal("accepted 2x16")
	}
}

func TestAllCoversEveryShardOnce(t *testing.T) {
	r, _, _ := router(t)
	seen := map[string]bool{}
	for _, s := range r.All() {
		key := s.Table("t")
		if (s.DB == r.dbs[1]) != (s.Index >= 32) {
			t.Fatalf("shard %d in wrong db", s.Index)
		}
		if seen[key] {
			t.Fatalf("duplicate %s", key)
		}
		seen[key] = true
	}
	if len(seen) != idgen.Shards {
		t.Fatalf("covered %d", len(seen))
	}
}
