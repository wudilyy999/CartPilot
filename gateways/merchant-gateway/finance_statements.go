package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
	"github.com/cloudwego/hertz/pkg/app"
)

var movementLabels = map[string]string{"order_settle": "订单结算", "commission": "平台佣金", "refund": "售后退款", "settlement": "结算划转", "withdraw": "提现", "withdraw_return": "提现退回", "subsidy": "平台补贴", "adjustment": "账户调整"}

func (g *gateway) financeLedger(ctx context.Context, c *app.RequestContext) {
	_, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &settlement.ShopLedgerReq{ShopId: current(c).shop, PageSize: size, EntryType: new(c.Query("type")), Cursor: new(c.Query("cursor"))}
	result, err := g.settlement.ListShopLedger(ctx, req)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(result.Items))
	for _, row := range result.Items {
		direction := "转入"
		if row.AmountCents < 0 {
			direction = "转出"
		}
		items = append(items, map[string]any{"id": row.Id, "type": row.EntryType, "account": row.Account, "time": timestamp(row.TimeMs), "biz_no": row.BizNo, "amount_cents": row.AmountCents, "balance_after_cents": row.BalanceAfterCents, "description": movementLabels[row.EntryType] + " · " + direction})
	}
	out := map[string]any{"items": items, "has_more": result.IsSetNextCursor()}
	if result.IsSetNextCursor() {
		out["next_cursor"] = result.GetNextCursor()
	}
	c.JSON(http.StatusOK, out)
}

func statementView(row *settlement.ShopStatement) map[string]any {
	period := time.UnixMilli(row.CutoffAtMs).In(time.FixedZone("Asia/Shanghai", 8*60*60)).Format("2006-01-02 15:04")
	item := map[string]any{"id": id(row.Id), "period": period + " 截止", "order_count": row.OrderCount, "gross_cents": row.GrossCents, "commission_cents": row.CommissionCents, "refund_cents": row.RefundCents, "subsidy_cents": row.SubsidyCents, "net_cents": row.NetCents, "status": row.Status}
	if row.IsSetSettledAtMs() {
		item["settled_at"] = timestamp(row.GetSettledAtMs())
	}
	return item
}

func (g *gateway) financeStatements(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	result, err := g.settlement.ListShopStatements(ctx, &settlement.ShopStatementsReq{ShopId: current(c).shop, Page: page, PageSize: size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]map[string]any, 0, len(result.Items))
	for _, row := range result.Items {
		items = append(items, statementView(row))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": result.Total, "page": page, "page_size": size})
}

func (g *gateway) ownStatement(ctx context.Context, c *app.RequestContext) (*settlement.ShopStatement, error) {
	number, err := parseID("id", c.Param("id"))
	if err != nil {
		return nil, err
	}
	result, err := g.settlement.ListShopStatements(ctx, &settlement.ShopStatementsReq{ShopId: current(c).shop, Id: &number, Page: 1, PageSize: 1})
	if err != nil {
		return nil, err
	}
	if len(result.Items) == 0 {
		return nil, errs.NotFound
	}
	return result.Items[0], nil
}

func (g *gateway) financeStatement(ctx context.Context, c *app.RequestContext) {
	_, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	row, err := g.ownStatement(ctx, c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	lines, err := g.settlement.ListShopStatementLines(ctx, &settlement.CycleDetailReq{ShopId: current(c).shop, Id: row.Id, PageSize: size, AfterOrderNo: new(c.Query("cursor"))})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	out := statementView(row)
	out["lines"] = lines.Items
	out["lines_note"] = fmt.Sprintf("共 %d 笔已纳入结算的订单，本页 %d 笔。", row.OrderCount, len(lines.Items))
	out["download_url"] = routePrefix + "/finance/statements/" + id(row.Id) + "/file"
	if lines.IsSetNextOrderNo() {
		out["next_cursor"] = lines.GetNextOrderNo()
	}
	c.JSON(http.StatusOK, out)
}

func (g *gateway) financeStatementFile(ctx context.Context, c *app.RequestContext) {
	row, err := g.ownStatement(ctx, c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	req := &settlement.CycleDetailReq{ShopId: current(c).shop, Id: row.Id, PageSize: 100}
	var body bytes.Buffer
	body.WriteString("\uFEFF")
	writer := csv.NewWriter(&body)
	err = writer.Write([]string{"订单号", "实付（分）", "佣金（分）", "退款（分）", "补贴（分）", "应结（分）"})
	var count int64
	for err == nil {
		var lines *settlement.StatementLines
		lines, err = g.settlement.ListShopStatementLines(ctx, req)
		if err != nil {
			break
		}
		for _, l := range lines.Items {
			err = writer.Write([]string{l.OrderNo, strconv.FormatInt(l.PayCents, 10), strconv.FormatInt(l.CommissionCents, 10), strconv.FormatInt(l.RefundCents, 10), strconv.FormatInt(l.SubsidyCents, 10), strconv.FormatInt(l.SettleCents, 10)})
			if err != nil {
				break
			}
			count++
		}
		if !lines.IsSetNextOrderNo() {
			break
		}
		req.AfterOrderNo = lines.NextOrderNo
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		g.fail(ctx, c, err)
		return
	}
	if count != row.OrderCount {
		g.fail(ctx, c, errs.Conflict("statement_changed"))
		return
	}
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="statement-%d.csv"`, row.Id))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", body.Bytes())
}
