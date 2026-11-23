// Package sharding 是订单库的轻量分片路由（docs/platform/09 §7、13 D7）。
//
// 64 个逻辑分片 = 2 库 × 32 表；分片号 = buyer_id % 64，或从单号末两位基因解析。
// 分片号 s 落在库 s/32 的表 {base}_{s}（表名使用全局分片号 00–63，库 0 存 00–31，库 1 存 32–63）。
// 以后扩成 4 库时，只需把一半的表原样搬到新库并修改每库表数，表名与单号都不变。
package sharding

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/Zesadv7/voyacart-agent/pkg/idgen"
)

type Router struct {
	dbs         []*sql.DB
	tablesPerDB int
}

// New 要求 len(dbs) × tablesPerDB = idgen.Shards。
func New(dbs []*sql.DB, tablesPerDB int) (*Router, error) {
	if len(dbs) == 0 || tablesPerDB <= 0 || len(dbs)*tablesPerDB != idgen.Shards {
		return nil, fmt.Errorf("sharding: %d 库 × %d 表 ≠ %d 分片", len(dbs), tablesPerDB, idgen.Shards)
	}
	return &Router{dbs: dbs, tablesPerDB: tablesPerDB}, nil
}

type Shard struct {
	DB    *sql.DB
	Index int // 0..63
	r     *Router
}

func (r *Router) ByShard(index int) Shard {
	return Shard{DB: r.dbs[index/r.tablesPerDB], Index: index, r: r}
}

func (r *Router) ByBuyer(buyerID int64) Shard { return r.ByShard(idgen.Gene(buyerID)) }

func (r *Router) ByNo(no string) (Shard, error) {
	gene, err := idgen.ParseGene(no)
	if err != nil {
		return Shard{}, err
	}
	return r.ByShard(gene), nil
}

// All 返回全部分片，供兜底扫描任务逐片执行。
func (r *Router) All() []Shard {
	out := make([]Shard, idgen.Shards)
	for i := range out {
		out[i] = r.ByShard(i)
	}
	return out
}

// Table 返回物理表名，例如 shop_order_37。
func (s Shard) Table(base string) string {
	return fmt.Sprintf("%s_%02d", base, s.Index)
}

// SQL 把语句中的 {表名} 占位替换为物理表名，例如 "SELECT … FROM {trade} WHERE …"。
func (s Shard) SQL(query string, bases ...string) string {
	pairs := make([]string, 0, len(bases)*2)
	for _, b := range bases {
		pairs = append(pairs, "{"+b+"}", s.Table(b))
	}
	return strings.NewReplacer(pairs...).Replace(query)
}
