package main

import (
	"context"
	"net/http"
	"slices"
	"strconv"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/route"
	"github.com/google/uuid"

	"github.com/Zesadv7/voyacart-agent/api/gen/merchant"
	"github.com/Zesadv7/voyacart-agent/api/gen/settlement"
	"github.com/Zesadv7/voyacart-agent/pkg/errs"
)

func (g *gateway) registerFinance(r *route.RouterGroup) {
	r.GET("/finance/ledger", g.require("finance.view", g.financeLedger))
	r.GET("/finance/statements", g.require("finance.view", g.financeStatements))
	r.GET("/finance/statements/:id", g.require("finance.view", g.financeStatement))
	r.GET("/finance/statements/:id/file", g.require("finance.view", g.financeStatementFile))
	r.GET("/finance/account", g.require("finance.view", g.financeAccount))
	r.GET("/finance/withdrawals", g.require("finance.view", g.listWithdrawals))
	r.GET("/finance/withdrawals/by-request/:key", g.require("finance.view", g.withdrawalByRequest))
	r.POST("/finance/withdrawals", g.require("finance.view", g.idempotent(staffSubject, g.withdraw, g.withdrawInFlight)))
}

func (g *gateway) withdrawalByRequest(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	if c.Query("shop_id") != id(who.shop) || c.Query("staff_id") != id(who.staff) {
		g.fail(ctx, c, errs.New(http.StatusConflict, "SHOP_CONTEXT_CHANGED", "账号或店铺已变化，请切回原店铺核对提现"))
		return
	}
	amount, err := strconv.ParseInt(c.Query("amount_cents"), 10, 64)
	key := c.Param("key")
	if err != nil || amount <= 0 || len(key) != 36 || uuid.Validate(key) != nil {
		g.fail(ctx, c, errs.Invalid("提现原始请求号或金额不正确"))
		return
	}
	row, err := g.settlement.GetWithdrawalByRequest(ctx, &settlement.WithdrawReq{
		ShopId: who.shop, AmountCents: amount, BizNo: g.domainRequestKey(c, "finance.withdraw", key),
	})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusOK, toWithdrawal(row))
}

func (g *gateway) financeAccount(ctx context.Context, c *app.RequestContext) {
	who := current(c)
	out := map[string]any{"min_withdraw_cents": 1, "shop_id": id(who.shop), "staff_id": id(who.staff)}
	for _, field := range []string{"pending", "available", "frozen"} {
		row, err := g.settlement.GetAccount(ctx, &settlement.GetAccountReq{
			OwnerType: "merchant", OwnerId: who.shop, Type: "merchant_" + field,
		})
		// 分账户在首笔入账时创建，此前该账户的账面余额为零。
		if errs.Is(err, errs.NotFound) {
			out[field+"_cents"] = int64(0)
			continue
		}
		if err != nil {
			g.fail(ctx, c, err)
			return
		}
		out[field+"_cents"] = row.GetBalanceCents()
	}
	c.JSON(http.StatusOK, out)
}

type withdrawalView struct {
	ID      string `json:"id"`
	Amount  int64  `json:"amount_cents"`
	Status  string `json:"status"`
	Created string `json:"created_at"`
}

func toWithdrawal(row *settlement.Withdrawal) withdrawalView {
	status := row.GetStatus()
	if status == "frozen" {
		status = "pending_review"
	}
	return withdrawalView{id(row.GetId()), row.GetAmountCents(), status, timestamp(row.GetCreatedAtMs())}
}

func (g *gateway) withdrawalInput(ctx context.Context, c *app.RequestContext) *settlement.WithdrawReq {
	var in struct {
		Amount int64  `json:"amount_cents"`
		Shop   string `json:"shop_id"`
		Staff  string `json:"staff_id"`
	}
	if !g.decode(ctx, c, &in) {
		return nil
	}
	if in.Amount <= 0 {
		g.fail(ctx, c, errs.InvalidField("amount_cents", "提现金额必须大于零"))
		return nil
	}
	who := current(c)
	if in.Shop != id(who.shop) || in.Staff != id(who.staff) {
		g.fail(ctx, c, errs.New(http.StatusConflict, "SHOP_CONTEXT_CHANGED", "账号或店铺已变化，请切回原店铺核对提现"))
		return nil
	}
	if who.access.GetRole() != "owner" && who.access.GetRole() != "finance" {
		g.fail(ctx, c, errs.PermissionDenied.With("permission", "finance.withdraw"))
		return nil
	}
	return &settlement.WithdrawReq{BizNo: g.domainRequest(c, "finance.withdraw"), ShopId: who.shop, AmountCents: in.Amount}
}

func (g *gateway) withdrawInFlight(ctx context.Context, c *app.RequestContext) {
	req := g.withdrawalInput(ctx, c)
	if req == nil {
		return
	}
	prior, err := g.settlement.GetWithdrawalByRequest(ctx, req)
	if errs.Is(err, errs.NotFound) {
		err = errs.IdempotencyInFlight
	}
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	c.JSON(http.StatusCreated, toWithdrawal(prior))
}

func (g *gateway) withdraw(ctx context.Context, c *app.RequestContext) {
	req := g.withdrawalInput(ctx, c)
	if req == nil {
		return
	}
	access := current(c).access
	// 员工权限与店铺权威状态分别核对。状态未确认 active 时，只允许读这笔原请求。
	shop, stateErr := g.merchant.GetShop(ctx, &merchant.ByIdReq{Id: req.ShopId})
	if stateErr != nil || shop.GetStatus() != "active" || !slices.Contains(access.GetPermissions(), "finance.withdraw") {
		existing, err := g.settlement.GetWithdrawalByRequest(ctx, req)
		switch {
		case err == nil:
			c.JSON(http.StatusCreated, toWithdrawal(existing))
		case !errs.Is(err, errs.NotFound):
			g.fail(ctx, c, err)
		case errs.Is(stateErr, errs.NotFound):
			g.fail(ctx, c, stateErr)
		case stateErr != nil:
			g.fail(ctx, c, errs.Degraded("merchant_shop_state"))
		case shop.GetStatus() == "frozen" || access.GetShop().GetStatus() == "frozen":
			g.fail(ctx, c, errs.Business("SHOP_FROZEN", "店铺已被冻结，暂不能提现"))
		case shop.GetStatus() != "active":
			g.fail(ctx, c, errs.Business("SHOP_NOT_ACTIVE", "店铺未处于营业状态，暂不能提现"))
		default:
			g.fail(ctx, c, errs.PermissionDenied.With("permission", "finance.withdraw"))
		}
		return
	}
	if _, err := g.settlement.Withdraw(ctx, req); err != nil {
		g.fail(ctx, c, err)
		return
	}
	existing, err := g.settlement.GetWithdrawalByRequest(ctx, req)
	if err != nil {
		// 写入已确认；同键重试走原请求查询，不能按最新一笔提现推断。
		g.fail(ctx, c, errs.OutcomeUnknown)
		return
	}
	c.JSON(http.StatusCreated, toWithdrawal(existing))
}

func (g *gateway) listWithdrawals(ctx context.Context, c *app.RequestContext) {
	page, size, err := pageArgs(c)
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	rows, err := g.settlement.ListShopWithdrawals(ctx, &settlement.ShopWithdrawalsReq{ShopId: current(c).shop, Page: page, PageSize: size})
	if err != nil {
		g.fail(ctx, c, err)
		return
	}
	items := make([]withdrawalView, 0, len(rows.GetItems()))
	for _, row := range rows.GetItems() {
		items = append(items, toWithdrawal(row))
	}
	c.JSON(http.StatusOK, map[string]any{"items": items, "total": rows.GetTotal(), "page": page, "page_size": size})
}
