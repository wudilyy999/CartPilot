package service

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/order"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/Zesadv7/voyacart-agent/pkg/sharding"
)

func (s *Service) ListOpsOrders(ctx context.Context, req *order.OpsOrdersReq) (*order.OpsOrdersPage, error) {
	page, size := int(req.Page), int(req.PageSize)
	if req.FromMs <= 0 || req.ToMs <= req.FromMs || req.ToMs-req.FromMs > (31*24*time.Hour).Milliseconds() ||
		page < 1 || size < 1 || size > 100 || page > 5000/size || req.IsSetBuyerId() && req.GetBuyerId() <= 0 || req.IsSetShopId() && req.GetShopId() <= 0 {
		return nil, errs.Invalid("请使用 31 天以内的时间范围与有效分页")
	}
	if err := s.needCheckout(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	shards := s.router.All()
	where := " WHERE created_at>=? AND created_at<?"
	args := []any{time.UnixMilli(req.FromMs).UTC(), time.UnixMilli(req.ToMs).UTC()}
	if req.IsSetBuyerId() {
		shards = []sharding.Shard{s.router.ByBuyer(req.GetBuyerId())}
		where += " AND buyer_id=?"
		args = append(args, req.GetBuyerId())
	}
	if req.IsSetShopId() {
		where += " AND shop_id=?"
		args = append(args, req.GetShopId())
	}
	byDB := map[*sql.DB][]sharding.Shard{}
	for _, shard := range shards {
		byDB[shard.DB] = append(byDB[shard.DB], shard)
	}
	type row struct {
		view     *order.OpsOrderListRow
		buyer    int64
		receiver []byte
	}
	candidates := []row{}
	out := &order.OpsOrdersPage{Items: []*order.OpsOrderListRow{}}
	for db, shards := range byDB {
		queryArgs := make([]any, 0, len(args)*len(shards)+1)
		parts := make([]string, 0, len(shards))
		for _, shard := range shards {
			parts = append(parts, shard.SQL(`SELECT order_no,trade_no,shop_id,shop_name,status,pay_cents,created_at,buyer_id,receiver
 FROM {shop_order}`+where, "shop_order"))
			queryArgs = append(queryArgs, args...)
		}
		query := "SELECT selected.*,COUNT(*) OVER() FROM (" + strings.Join(parts, " UNION ALL ") +
			") selected ORDER BY created_at DESC,order_no DESC LIMIT ?"
		rows, err := db.QueryContext(ctx, query, append(queryArgs, page*size)...)
		if err != nil {
			return nil, fmt.Errorf("order: 检索平台订单: %w", err)
		}
		var total int64
		for rows.Next() {
			v := &order.OpsOrderListRow{}
			var created time.Time
			var buyer int64
			var receiver []byte
			if err := rows.Scan(&v.OrderNo, &v.TradeNo, &v.ShopId, &v.ShopName, &v.Status, &v.PayCents, &created, &buyer, &receiver, &total); err != nil {
				rows.Close()
				return nil, err
			}
			v.CreatedAtMs = created.UnixMilli()
			candidates = append(candidates, row{view: v, buyer: buyer, receiver: receiver})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
		out.Total += total
	}
	slices.SortFunc(candidates, func(a, b row) int {
		if a.view.CreatedAtMs != b.view.CreatedAtMs {
			if a.view.CreatedAtMs > b.view.CreatedAtMs {
				return -1
			}
			return 1
		}
		return strings.Compare(b.view.OrderNo, a.view.OrderNo)
	})
	start := (page - 1) * size
	for _, candidate := range candidates[min(start, len(candidates)):min(start+size, len(candidates))] {
		// 历史订单可能没有收货资料。仅展示已存在并可解密的收货手机号掩码。
		if len(candidate.receiver) > 0 {
			masked, err := s.shopReceiver(candidate.receiver, candidate.buyer)
			if err != nil {
				return nil, err
			}
			candidate.view.BuyerMasked = masked.PhoneMasked
		}
		out.Items = append(out.Items, candidate.view)
	}
	return out, nil
}

func (s *Service) GetOpsOrderDashboard(ctx context.Context, req *order.OpsDashboardReq) (*order.OpsOrderDashboard, error) {
	now := time.Now()
	if req.ReadAtMs <= 0 || !time.UnixMilli(req.ReadAtMs).Before(now.Add(time.Minute)) || !time.UnixMilli(req.ReadAtMs).After(now.Add(-time.Minute)) {
		return nil, errs.InvalidField("read_at_ms", "看板读取时刻不合法")
	}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	asOf := time.UnixMilli(req.ReadAtMs).In(beijing)
	today := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, beijing)
	window := asOf.Truncate(time.Minute).Add(-59 * time.Minute).UTC()
	out := &order.OpsOrderDashboard{Minutes: make([]*order.OpsOrderMinute, 60)}
	for i := range out.Minutes {
		out.Minutes[i] = &order.OpsOrderMinute{MinuteMs: window.Add(time.Duration(i) * time.Minute).UnixMilli()}
	}
	byDB := map[*sql.DB][]sharding.Shard{}
	for _, shard := range s.router.All() {
		byDB[shard.DB] = append(byDB[shard.DB], shard)
	}
	since := window
	if today.Before(since) {
		since = today.UTC()
	}
	for db, shards := range byDB {
		parts := make([]string, 0, len(shards)*3)
		args := make([]any, 0, len(shards)*8)
		for _, shard := range shards {
			parts = append(parts,
				shard.SQL(`SELECT 1 kind,TIMESTAMPDIFF(MINUTE,?,created_at) n,COUNT(*) amount,0 paid
 FROM {shop_order} WHERE created_at>=? AND created_at<? GROUP BY n`, "shop_order"),
				shard.SQL(`SELECT 2 kind,TIMESTAMPDIFF(MINUTE,?,paid_at) n,SUM(pay_cents) amount,0 paid
 FROM {shop_order} WHERE paid_at>=? AND paid_at<? GROUP BY n`, "shop_order"),
				shard.SQL(`SELECT 3 kind,0 n,COUNT(*) amount,COALESCE(SUM(paid_payment_no<>''),0) paid
 FROM {trade} WHERE created_at>=? AND created_at<?`, "trade"))
			args = append(args, since, since, asOf.UTC(), since, since, asOf.UTC(), today.UTC(), asOf.UTC())
		}
		rows, err := db.QueryContext(ctx, "SELECT kind,n,SUM(amount),SUM(paid) FROM ("+strings.Join(parts, " UNION ALL ")+") v GROUP BY kind,n", args...)
		if err != nil {
			return nil, fmt.Errorf("order: 汇总运营看板: %w", err)
		}
		for rows.Next() {
			var kind int
			var minute, amount, paid int64
			if err := rows.Scan(&kind, &minute, &amount, &paid); err != nil {
				rows.Close()
				return nil, err
			}
			at := since.Add(time.Duration(minute) * time.Minute)
			slot := int(at.Sub(window) / time.Minute)
			switch kind {
			case 1:
				if !at.Before(today) {
					out.OrdersToday += amount
				}
				if slot >= 0 && slot < len(out.Minutes) {
					out.Minutes[slot].Orders += amount
				}
			case 2:
				if !at.Before(today) {
					out.GmvTodayCents += amount
				}
				if slot >= 0 && slot < len(out.Minutes) {
					out.Minutes[slot].GmvCents += amount
				}
			case 3:
				out.CreatedTradesToday += amount
				out.PaidTradesToday += paid
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return out, nil
}
